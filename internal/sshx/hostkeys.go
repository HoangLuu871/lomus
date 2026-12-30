package sshx

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

var knownHostsMu sync.Mutex

// hostKeyCheck returns the host key callback, and the key algorithms to ask for.
// Known key types go first: otherwise a server that also has a newer key type
// would look as if its key had changed.
func (d *Dialer) hostKeyCheck(ctx context.Context, r *Resolved, reached func()) (ssh.HostKeyCallback, []string, error) {
	var files []string
	hasCA := false
	for _, f := range r.KnownHosts {
		if b, err := os.ReadFile(f); err == nil {
			files = append(files, f)
			hasCA = hasCA || strings.Contains(string(b), "@cert-authority")
		}
	}
	known, err := knownhosts.New(files...)
	if err != nil {
		return nil, nil, fmt.Errorf("could not read known_hosts: %w", err)
	}
	name := net.JoinHostPort(r.HostName, r.Port)
	if r.HostKeyAlias != "" {
		name = net.JoinHostPort(r.HostKeyAlias, "22")
	}
	// The remote address is irrelevant here: a proxied connection has none.
	noAddr := &net.TCPAddr{IP: net.IPv4zero}

	// Same preference as OpenSSH, so a new host shows the fingerprint ssh would show.
	supported := append([]string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521},
		ssh.SupportedAlgorithms().HostKeys...)
	if hasCA {
		supported = ssh.SupportedAlgorithms().HostKeys
	}
	var algos []string
	if pub, _, err := ed25519.GenerateKey(nil); err == nil {
		probe, _ := ssh.NewPublicKey(pub)
		var ke *knownhosts.KeyError
		if errors.As(known(name, noAddr, probe), &ke) {
			for _, w := range ke.Want {
				t := w.Key.Type()
				if t == ssh.KeyAlgoRSA {
					algos = append(algos, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256)
				} else {
					algos = append(algos, t)
				}
			}
		}
	}
	for _, a := range supported {
		if (hasCA || !strings.Contains(a, "-cert-")) && !slices.Contains(algos, a) {
			algos = append(algos, a)
		}
	}

	check := func(_ string, _ net.Addr, key ssh.PublicKey) error {
		reached()
		err := known(name, noAddr, key)
		if err == nil {
			return nil
		}
		var ke *knownhosts.KeyError
		if !errors.As(err, &ke) {
			return err
		}
		if len(ke.Want) > 0 {
			return fmt.Errorf("the host key of %s has CHANGED (now %s). This can mean someone is intercepting the connection. If you know the server was reinstalled, run: ssh-keygen -R %q",
				r.HostName, ssh.FingerprintSHA256(key), knownhosts.Normalize(name))
		}
		switch r.StrictHostKey {
		case "yes", "true":
			return fmt.Errorf("the host key of %s is not in known_hosts, and StrictHostKeyChecking is on", r.HostName)
		case "accept-new", "no", "false", "off":
		default:
			answer, err := d.Ask(ctx, Prompt{Host: r.Target, Kind: "hostkey",
				Message: fmt.Sprintf("First connection to %s.\n%s key fingerprint:\n%s", knownhosts.Normalize(name), key.Type(), ssh.FingerprintSHA256(key))})
			if err != nil {
				return err
			}
			if answer != "yes" {
				return errors.New("host key not accepted")
			}
		}
		return appendKnownHost(r, name, key)
	}
	return check, algos, nil
}

func appendKnownHost(r *Resolved, name string, key ssh.PublicKey) error {
	if len(r.KnownHosts) == 0 {
		return nil
	}
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	path := r.KnownHosts[0]
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	line := knownhosts.Line([]string{name}, key) + "\n"
	// Do not glue the entry to an unfinished last line.
	if old, err := os.ReadFile(path); err == nil && len(old) > 0 && old[len(old)-1] != '\n' {
		line = "\n" + line
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("could not save the host key: %w", err)
	}
	_, err = f.WriteString(line)
	return errors.Join(err, f.Close())
}
