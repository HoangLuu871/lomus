package agents

import (
	"strings"
	"testing"
)

func TestWindowsKind(t *testing.T) {
	for _, c := range []struct {
		args []string
		want Kind
	}{
		{[]string{"Claude.exe"}, Claude},
		{[]string{"codex.exe", "resume"}, Codex},
		{[]string{`node.exe`, `C:\Users\a b\npm\node_modules\@anthropic-ai\claude-code\cli.js`}, Claude},
		{[]string{"node.exe", `C:\x\node_modules\@mariozechner\pi-coding-agent\dist\cli.js`}, Pi},
		{[]string{"node.exe", "server.js"}, ""},
		{[]string{"powershell.exe"}, ""},
		{nil, ""},
	} {
		if got := windowsKind(c.args); got != c.want {
			t.Errorf("%q: %q, want %q", c.args, got, c.want)
		}
	}
}

func TestParseProbe(t *testing.T) {
	out := strings.Join([]string{
		"motd noise",
		"MARK meta", "Linux", "/home/dev",
		"MARK sessions",
		`{"id":"l00000001","name":"api","pid":100,"path":"/srv/api","title":"⠐ fix login","screen":"hello","attached":1}`,
		`{"id":"l00000002","name":"my web","pid":120,"path":"/srv/web","title":"","screen":"Do it?\n❯ 1. Yes\n  2. No"}`,
		`{"id":"l00000003","name":"plain","pid":110}`,
		`{"id":"../../evil","name":"x","pid":110}`,
		"MARK ps",
		"  PID  PPID TT ARGS",
		"  100 1 pts/0 -zsh",
		"  101 100 pts/0 claude --resume x",
		"  102 101 ? node /x/node_modules/@openai/codex/bin/codex.js", // started by claude
		"  110 1 pts/1 tail -f codex",
		"  120 1 pts/2 -fish",
		"  121 120 pts/2 node --no-warnings /h/node_modules/@earendil-works/pi-coding-agent/dist/cli.js",
		"  200 1 pts/9 -bash",
		"  201 200 pts/9 /home/dev/.local/bin/codex",
		"  300 1 ? claude", // no terminal: a background helper
		"  301 200 pts/9 sh -c claude --help",
	}, "\n")
	s := ParseProbe(out, "MARK")
	if s.OS != "Linux" || s.Home != "/home/dev" || len(s.Sessions) != 3 {
		t.Fatalf("snapshot: %+v", s)
	}
	api, web, plain := s.Sessions[0], s.Sessions[1], s.Sessions[2]
	if a := api.Agent; a == nil || a.Kind != Claude || a.PID != 101 || a.Status != Working || api.Attached != 1 {
		t.Errorf("api: %+v %+v", api, a)
	}
	if a := web.Agent; web.Name != "my web" || a == nil || a.Kind != Pi || a.Status != Waiting {
		t.Errorf("web: %+v %+v", web, a)
	}
	if plain.Agent != nil {
		t.Errorf("plain: %+v", plain.Agent)
	}
}

func TestClassify(t *testing.T) {
	for name, c := range map[string]struct {
		title, screen string
		want          Status
	}{
		"claude idle":       {"✳ Claude Code", "● Done. Would you like to deploy?\n❯ \n  ? for shortcuts", Idle},
		"claude working":    {"✳ x", "✻ Pondering… (12s · ↑ 1.2k tokens · esc to interrupt)\n❯ ", Working},
		"claude title spin": {"⠂ Fix tests", "❯ ", Working},
		"claude permission": {"✳ x", "Do you want to proceed?\n ❯ 1. Yes\n   2. No\n Esc to cancel", Waiting},
		"codex working":     {"", "• Working (3s • esc to interrupt)\n› ", Working},
		"codex approval":    {"", "Would you like to run the following command?\n› 1. Yes, proceed (y)\n  2. No", Waiting},
		"pi spinner":        {"pi - app", " ⠹ Working...\n────", Working},
		"claude trust":      {"box", "Trust this folder?\n ❯ No, exit\n   Yes, I trust this folder\n enter to confirm · esc to cancel", Waiting},
		"claude spin only":  {"✳ x", "✢ Puzzling… (3s · ↓ 95 tokens)\n────\n❯ \n────\n  Model: Haiku", Working},
		"claude finished":   {"✳ x", "⏺ Done.\n✻ Worked for 10s\n────\n❯ \n────\n  ? for shortcuts", Idle},
		"codex sign-in":     {"", "> 1. Sign in with ChatGPT\n  2. Device code\n  Press enter to continue", Waiting},
		"quoted hint":       {"", "It says esc to cancel there.\na\nb\nc\n❯ ", Idle},
		"numbered prose":    {"", "Steps:\n 1. build\n 2. test\n❯ ", Idle},
		"old spinner":       {"", "⠹ Loading\n" + strings.Repeat("line\n", 30), Idle},
		"empty":             {"", "", Idle},
	} {
		if got := Classify(c.title, c.screen); got != c.want {
			t.Errorf("%s: got %s, want %s", name, got, c.want)
		}
	}
}
