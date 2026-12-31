// Package agents finds coding agents on a host from its Lomus sessions and
// process table, and works out what each one is doing from its screen.
package agents

import (
	"encoding/json"
	"path"
	"regexp"
	"strconv"
	"strings"

	"lomus/internal/session"
)

type Kind string

const (
	Claude Kind = "claude"
	Codex  Kind = "codex"
	Pi     Kind = "pi"
)

type Status string

const (
	Working Status = "working"
	Waiting Status = "waiting" // needs an answer from the user
	Idle    Status = "idle"
)

type Agent struct {
	Kind   Kind   `json:"kind"`
	Status Status `json:"status"`
	PID    int    `json:"pid"`
	TTY    string `json:"tty"`
}

type Session struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Attached int    `json:"attached"`
	Path     string `json:"path"`
	Agent    *Agent `json:"agent"` // nil for a plain shell
}

// Snapshot is what one look at a host found.
type Snapshot struct {
	OS       string    `json:"os"`
	Home     string    `json:"home"`
	Sessions []Session `json:"sessions"`
}

// Helper is where the program that runs the sessions lives on a host, as sh sees it.
const Helper = `"$HOME/.lomus/bin/lomus"`

// ProbeScript lists sessions and processes. mark separates the parts and must be
// unguessable, because command lines are not under our control.
func ProbeScript(mark string) string {
	return `
echo "` + mark + ` meta"; uname -s; echo "$HOME"
echo "` + mark + ` sessions"
[ ! -x ` + Helper + ` ] || ` + Helper + ` list --json
echo "` + mark + ` ps"
ps -U "$(id -u)" -ww -o pid,ppid,tty,args 2>/dev/null || ps -o pid,ppid,tty,args
exit 0
`
}

func sections(out, mark string) map[string]string {
	m := map[string]string{}
	for _, part := range strings.Split("\n"+out, "\n"+mark+" ")[1:] {
		name, body, _ := strings.Cut(part, "\n")
		m[name] = body
	}
	return m
}

type proc struct {
	pid, ppid int
	tty       string
	kind      Kind
}

// ParseProbe turns ProbeScript output into a snapshot.
func ParseProbe(out, mark string) Snapshot {
	sec := sections(out, mark)
	meta := strings.Split(sec["meta"], "\n")
	snap := Snapshot{Sessions: []Session{}}
	if len(meta) >= 2 {
		snap.OS, snap.Home = strings.TrimSpace(meta[0]), strings.TrimSpace(meta[1])
	}

	procs, children := parsePS(sec["ps"])
	inSession := map[int]bool{}
	for _, line := range strings.Split(sec["sessions"], "\n") {
		var i session.Info
		if json.Unmarshal([]byte(line), &i) != nil || !session.ValidID(i.ID) {
			continue
		}
		snap.Sessions = append(snap.Sessions, describe(i, procs, children, inSession))
	}
	return snap
}

func describe(i session.Info, procs map[int]*proc, children map[int][]int, seen map[int]bool) Session {
	s := Session{ID: i.ID, Name: i.Name, Attached: i.Attached, Path: i.Path}
	if p := firstAgent(i.PID, procs, children, seen); p != nil {
		s.Agent = &Agent{Kind: p.kind, Status: Classify(i.Title, i.Screen), PID: p.pid, TTY: p.tty}
	}
	return s
}

func parsePS(out string) (map[int]*proc, map[int][]int) {
	procs, children := map[int]*proc{}, map[int][]int{}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, err := strconv.Atoi(f[0])
		if err != nil {
			continue
		}
		p := &proc{pid: pid, ppid: atoi(f[1]), tty: f[2], kind: kindOf(f[3:])}
		procs[pid] = p
		children[p.ppid] = append(children[p.ppid], pid)
	}
	return procs, children
}

// firstAgent walks a session's process tree breadth first, so an agent that
// started another agent is the one reported. It marks the whole tree as seen.
func firstAgent(root int, procs map[int]*proc, children map[int][]int, seen map[int]bool) *proc {
	var found *proc
	for queue := []int{root}; len(queue) > 0; queue = queue[1:] {
		pid := queue[0]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		if p := procs[pid]; p != nil && p.kind != "" && found == nil {
			found = p
		}
		queue = append(queue, children[pid]...)
	}
	return found
}

var runners = map[string]bool{"node": true, "bun": true, "sh": true, "bash": true, "zsh": true, "dash": true, "env": true}

// kindOf recognises an agent from its command line: either the program itself,
// or the script an interpreter was given.
func kindOf(args []string) Kind {
	name := base(args[0])
	if k := kindByName(name); k != "" {
		return k
	}
	if !runners[name] {
		return ""
	}
	for _, a := range args[1:] {
		if strings.HasPrefix(a, "-") {
			if a == "-c" || a == "-lc" {
				return "" // a shell one-liner that only mentions an agent
			}
			continue
		}
		switch {
		case strings.Contains(a, "@anthropic-ai/claude-code/"):
			return Claude
		case strings.Contains(a, "@openai/codex/"):
			return Codex
		case strings.Contains(a, "/pi-coding-agent/"):
			return Pi
		}
		return kindByName(base(a))
	}
	return ""
}

func base(s string) string { return path.Base(strings.TrimPrefix(s, "-")) }

func kindByName(n string) Kind {
	switch k := Kind(n); k {
	case Claude, Codex, Pi:
		return k
	}
	return ""
}

func atoi(s string) int { n, _ := strconv.Atoi(strings.TrimSpace(s)); return n }

var (
	menuCursor = regexp.MustCompile(`^[\s│|┃]*[❯›>]\s*\d+[.)]\s`)
	menuOption = regexp.MustCompile(`^[\s│|┃]*\d+[.)]\s`)
	interrupt  = regexp.MustCompile(`(?i)\b(esc|ctrl\+c|escape)\b.{0,12}to interrupt`)
	// The key hints under a question, such as "enter to confirm · esc to cancel".
	question = regexp.MustCompile(`(?i)\b(esc to cancel|(press )?enter to (confirm|continue|select|submit))\b`)
	// Claude Code's own spinner: "✢ Puzzling… (3s · ↓ 95 tokens)".
	claudeSpin = regexp.MustCompile(`^\s*[·✢✳✶✻✽*]\s\S.{0,60}…(\s\(|\s*$)`)
)

// Classify reads the bottom of an agent's screen. A numbered menu with a
// cursor on it, or key hints for confirming on the last lines, is how Claude
// Code and Codex ask for a decision. A spinner or an "esc to interrupt" hint
// means work is under way.
func Classify(title, screen string) Status {
	var lines []string
	for _, l := range strings.Split(screen, "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	cursor, option, busy := false, false, false
	asking := false
	for i, l := range lines {
		asking = asking || (i >= len(lines)-3 && question.MatchString(l))
		cursor = cursor || menuCursor.MatchString(l)
		option = option || menuOption.MatchString(l)
		busy = busy || interrupt.MatchString(l) || startsWithSpinner(l) || claudeSpin.MatchString(l)
	}
	switch {
	case asking || cursor && option:
		return Waiting
	case busy || startsWithSpinner(title):
		return Working
	}
	return Idle
}

// startsWithSpinner looks for a braille spinner frame followed by a space.
func startsWithSpinner(s string) bool {
	r := []rune(strings.TrimLeft(s, " │|┃"))
	return len(r) > 1 && r[0] > 0x2800 && r[0] <= 0x28FF && r[1] == ' '
}
