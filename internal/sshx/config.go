// Package sshx opens SSH connections the way the user's own ssh command would.
// Host settings come from "ssh -G", so Include, Match, ProxyJump and friends
// behave the same as in a terminal; the connection itself is pure Go.
package sshx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Resolved is the effective ssh configuration for one target.
type Resolved struct {
	Target        string
	HostName      string
	Port          string
	User          string
	HostKeyAlias  string
	ProxyJump     string
	ProxyCommand  string
	IdentityAgent string
	StrictHostKey string
	IdentityFiles []string
	KnownHosts    []string // user files first; new keys go to the first one
	IdentityOnly  bool
}

// ConfigHosts returns the concrete Host names in an ssh config file and its
// includes, in file order. Wildcard and negated patterns are left out.
func ConfigHosts(path string) []string {
	var out []string
	walkConfig(path, 0, func(alias string) {
		if !slices.Contains(out, alias) {
			out = append(out, alias)
		}
	})
	return out
}

func walkConfig(path string, depth int, add func(string)) {
	f, err := os.Open(path)
	if err != nil || depth > 16 {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, args := splitConfigLine(sc.Text())
		switch key {
		case "host":
			for _, a := range args {
				if !strings.ContainsAny(a, "*?!") && ValidTarget(a) == nil {
					add(a)
				}
			}
		case "include":
			for _, a := range args {
				p := ExpandHome(a)
				if !filepath.IsAbs(p) {
					p = filepath.Join(HomeDir(), ".ssh", p)
				}
				matches, _ := filepath.Glob(p)
				for _, m := range matches {
					walkConfig(m, depth+1, add)
				}
			}
		}
	}
}

// splitConfigLine splits "Key value value" or "Key=value", honouring quotes.
func splitConfigLine(line string) (string, []string) {
	line = strings.TrimSpace(line)
	i := strings.IndexAny(line, " \t=")
	if line == "" || line[0] == '#' || i < 0 {
		return "", nil
	}
	key := strings.ToLower(line[:i])
	rest := strings.TrimSpace(line[i:])
	rest = strings.TrimSpace(strings.TrimPrefix(rest, "="))
	var args []string
	var cur strings.Builder
	quoted, has := false, false
	flush := func() {
		if has {
			args = append(args, cur.String())
		}
		cur.Reset()
		has = false
	}
	for _, r := range rest {
		switch {
		case r == '"':
			quoted, has = !quoted, true
		case !quoted && (r == ' ' || r == '\t'):
			flush()
		case !quoted && r == '#' && !has:
			return key, args
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	flush()
	return key, args
}

var targetRe = regexp.MustCompile(`^[A-Za-z0-9_.@:%\[\]+][A-Za-z0-9_.@:%\[\]+-]*$`)

// ValidTarget rejects anything ssh could read as an option or a shell could expand.
func ValidTarget(t string) error {
	if !targetRe.MatchString(t) {
		return fmt.Errorf("%q is not a valid SSH host. Use an SSH config name, user@host or user@host:port", t)
	}
	return nil
}

// Resolve asks the installed ssh for the effective configuration of target.
// configFile replaces the default config files; it is normally empty.
func Resolve(ctx context.Context, configFile, target string) (*Resolved, error) {
	if err := ValidTarget(target); err != nil {
		return nil, err
	}
	arg := target
	hostPart := target[strings.LastIndex(target, "@")+1:]
	if strings.Count(hostPart, ":") == 1 || strings.HasPrefix(hostPart, "[") {
		arg = "ssh://" + target
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"-G", arg}
	if configFile != "" {
		args = append([]string{"-F", configFile}, args...)
	}
	cmd := exec.CommandContext(ctx, "ssh", args...)
	HideWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("the ssh command was not found; install the OpenSSH client")
	}
	if err != nil {
		return nil, fmt.Errorf("could not read SSH settings for %s: %s", target, firstLine(stderr.String(), err))
	}
	return parseResolved(target, string(out)), nil
}

func parseResolved(target, out string) *Resolved {
	r := &Resolved{Target: target, Port: "22"}
	var global []string
	for _, line := range strings.Split(out, "\n") {
		key, val, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		if val == "none" {
			val = ""
		}
		switch strings.ToLower(key) {
		case "hostname":
			r.HostName = val
		case "port":
			r.Port = val
		case "user":
			r.User = val
		case "hostkeyalias":
			r.HostKeyAlias = val
		case "proxyjump":
			r.ProxyJump = val
		case "proxycommand":
			r.ProxyCommand = val
		case "identityagent":
			r.IdentityAgent = val
		case "stricthostkeychecking":
			r.StrictHostKey = val
		case "identitiesonly":
			r.IdentityOnly = val == "yes"
		case "identityfile":
			if val != "" {
				r.IdentityFiles = append(r.IdentityFiles, val)
			}
		case "userknownhostsfile":
			r.KnownHosts = append(strings.Fields(val), r.KnownHosts...)
		case "globalknownhostsfile":
			global = strings.Fields(val)
		}
	}
	r.KnownHosts = append(r.KnownHosts, global...)
	for i, f := range r.IdentityFiles {
		r.IdentityFiles[i] = ExpandHome(r.expand(f))
	}
	for i, f := range r.KnownHosts {
		r.KnownHosts[i] = ExpandHome(r.expand(f))
	}
	r.IdentityAgent = ExpandHome(r.expand(r.IdentityAgent))
	return r
}

// expand replaces the ssh_config percent tokens that make sense here.
func (r *Resolved) expand(s string) string {
	local := ""
	if u, err := user.Current(); err == nil {
		local = u.Username
	}
	host, _ := os.Hostname()
	return strings.NewReplacer("%%", "%", "%h", r.HostName, "%p", r.Port, "%r", r.User,
		"%n", r.Target, "%d", HomeDir(), "%u", local, "%l", host).Replace(s)
}

// HomeDir is the user's home directory, or "" if unknown.
func HomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// ExpandHome expands a leading "~/".
func ExpandHome(p string) string {
	if p == "~" {
		return HomeDir()
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(HomeDir(), p[2:])
	}
	return p
}

func firstLine(s string, fallback error) string {
	if s = strings.TrimSpace(s); s == "" {
		return fallback.Error()
	}
	line, _, _ := strings.Cut(s, "\n")
	return line
}
