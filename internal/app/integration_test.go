package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"lomus/internal/agents"
	"lomus/internal/sshx"
)

// These tests run against a real sshd in Docker:
//
//	go generate ./internal/helper
//	docker build -t lomus-test-sshd testdata/sshd
//	LOMUS_SSH_TEST=1 go test ./internal/app

type rig struct {
	*App
	t         *testing.T
	container string
	dir       string

	mu     sync.Mutex
	out    map[string]*bytes.Buffer
	exits  map[string]TermExit
	asked  []sshx.Prompt
	answer func(sshx.Prompt) (string, bool)
}

func sh(t *testing.T, name string, args ...string) string {
	t.Helper()
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRig(t *testing.T) *rig {
	if os.Getenv("LOMUS_SSH_TEST") == "" {
		t.Skip("set LOMUS_SSH_TEST=1 to run against Docker")
	}
	t.Parallel()
	r := &rig{t: t, dir: t.TempDir(), out: map[string]*bytes.Buffer{}, exits: map[string]TermExit{}}
	r.container = sh(t, "docker", "run", "-d", "--init", "-p", "127.0.0.1::22", "lomus-test-sshd")
	t.Cleanup(func() { exec.Command("docker", "rm", "-f", r.container).Run() })
	port := r.port()

	sh(t, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", filepath.Join(r.dir, "plain"))
	sh(t, "ssh-keygen", "-q", "-t", "rsa", "-b", "2048", "-N", "open sesame", "-f", filepath.Join(r.dir, "locked"))
	for _, k := range []string{"plain.pub", "locked.pub"} {
		pub, _ := os.ReadFile(filepath.Join(r.dir, k))
		for _, u := range []string{"dev", "fishy"} {
			sh(t, "docker", "exec", "-u", u, r.container, "sh", "-c", "echo '"+strings.TrimSpace(string(pub))+"' >> ~/.ssh/authorized_keys; chmod 600 ~/.ssh/authorized_keys")
		}
	}
	common := fmt.Sprintf("  HostName 127.0.0.1\n  Port %s\n  User dev\n  IdentityAgent none\n  UserKnownHostsFile %s/known\n  GlobalKnownHostsFile none\n", port, r.dir)
	cfg := "Host box\n" + common + "  IdentityFile " + r.dir + "/plain\n" +
		"Host fish\n  User fishy\n" + common + "  IdentityFile " + r.dir + "/plain\n" +
		"Host locked\n" + common + "  IdentityFile " + r.dir + "/locked\n" +
		"Host pass\n" + common + "  IdentityFile none\n" +
		"Host inner\n  HostName 127.0.0.1\n  Port 22\n  User dev\n  ProxyJump box\n  IdentityAgent none\n  UserKnownHostsFile " + r.dir + "/known\n  IdentityFile " + r.dir + "/plain\n" +
		"Host viacmd\n  ProxyCommand nc 127.0.0.1 " + port + "\n" + common + "  IdentityFile " + r.dir + "/plain\n"
	path := filepath.Join(r.dir, "config")
	os.WriteFile(path, []byte(cfg), 0o600)

	r.answer = func(p sshx.Prompt) (string, bool) { return "yes", p.Kind == "hostkey" }
	r.App = New(filepath.Join(r.dir, "cfg"), path, r.onEvent)
	t.Cleanup(r.shutdown)
	r.until("sshd is up", func() bool {
		return exec.Command("ssh-keyscan", "-p", port, "127.0.0.1").Run() == nil
	})
	return r
}

func (r *rig) port() string {
	addr := sh(r.t, "docker", "port", r.container, "22/tcp")
	return addr[strings.LastIndex(addr, ":")+1:]
}

func (r *rig) onEvent(name string, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch d := data.(type) {
	case TermData:
		b, _ := base64.StdEncoding.DecodeString(d.Data)
		if r.out[d.ID] == nil {
			r.out[d.ID] = &bytes.Buffer{}
		}
		r.out[d.ID].Write(b)
		go r.AckTerminal(d.ID, len(b))
	case TermExit:
		r.exits[d.ID] = d
	case map[string]any:
		if name == "prompt" {
			p := d["prompt"].(sshx.Prompt)
			r.asked = append(r.asked, p)
			v, ok := r.answer(p)
			go r.Answer(d["id"].(string), v, ok)
		}
	}
}

func (r *rig) until(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	r.t.Fatalf("timed out waiting until %s; hosts: %+v", what, r.Hosts())
}

func (r *rig) view(target string) HostView {
	for _, h := range r.Hosts() {
		if h.Target == target {
			return h
		}
	}
	r.t.Fatalf("no host %s", target)
	return HostView{}
}

func (r *rig) screen(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.out[id] == nil {
		return ""
	}
	return r.out[id].String()
}

func (r *rig) kinds() (k []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, p := range r.asked {
		k = append(k, p.Kind)
	}
	return k
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func ok(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSessionsAndAgents(t *testing.T) {
	r := newRig(t)
	for _, host := range []string{"box", "fish"} { // bash and fish login shells
		ok(t, r.Connect(host))
		for kind, state := range map[string]agents.Status{"claude": agents.Working, "codex": agents.Waiting, "pi": agents.Idle} {
			user := map[string]string{"box": "dev", "fish": "fishy"}[host]
			sh(t, "docker", "exec", "-u", user, r.container, "sh", "-c", "echo "+string(state)+" > ~/.fake-state")
			id := must[string](t)(r.NewSession(host, kind+" one", "~", kind))
			r.until(host+" shows "+kind+" as "+string(state), func() bool {
				return slices.ContainsFunc(r.view(host).Snap.Sessions, func(s agents.Session) bool {
					return s.ID == id && s.Name == kind+" one" && s.Agent != nil && s.Agent.Kind == agents.Kind(kind) && s.Agent.Status == state
				})
			})
		}
	}
	if _, err := r.NewSession("box", "pi one", "~", ""); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("duplicate name: %v", err)
	}
	if _, err := r.NewSession("box", "x", "/nope", ""); err == nil || !strings.Contains(err.Error(), "No such folder") {
		t.Errorf("bad folder: %v", err)
	}
	if _, err := r.NewSession("box", "x'; touch /tmp/pwned; '", "~", ""); err == nil {
		t.Error("bad name accepted")
	}

	// An agent in a plain shell is not a session, so it is not listed.
	before := len(r.view("box").Snap.Sessions)
	ok(t, r.OpenTerminal("plain", "box", "", 80, 24))
	ok(t, r.WriteTerminal("plain", "claude\r"))
	r.until("it runs", func() bool {
		return strings.Contains(r.screen("plain"), "Do you want") || strings.Contains(r.screen("plain"), "ready") || strings.Contains(r.screen("plain"), "interrupt")
	})
	time.Sleep(pollEvery + time.Second)
	if n := len(r.view("box").Snap.Sessions); n != before {
		t.Errorf("%d sessions, want %d", n, before)
	}

	s := r.view("box").Snap.Sessions[0]
	ok(t, r.RenameSession("box", s.ID, "renamed"))
	r.until("renamed", func() bool {
		return r.view("box").Snap.Sessions[0].Name == "renamed" || r.view("box").Snap.Sessions[2].Name == "renamed"
	})
	for _, s := range r.view("box").Snap.Sessions {
		ok(t, r.KillSession("box", s.ID))
	}
	r.until("no sessions", func() bool { return len(r.view("box").Snap.Sessions) == 0 })
}

func TestTerminalSurvivesDrop(t *testing.T) {
	r := newRig(t)
	ok(t, r.Connect("box"))
	id := must[string](t)(r.NewSession("box", "work", "/tmp", ""))
	ok(t, r.OpenTerminal("a", "box", id, 100, 30))
	ok(t, r.WriteTerminal("a", "echo mark-$((40+2)) $(tput cols) héllo\r"))
	r.until("output arrives", func() bool { return strings.Contains(r.screen("a"), "mark-42 100 héllo") })
	r.ResizeTerminal("a", 90, 30)
	r.until("the new size is seen", func() bool {
		r.WriteTerminal("a", "tput cols\r")
		time.Sleep(200 * time.Millisecond)
		return strings.Contains(r.screen("a"), "90")
	})

	// Cut the connection from the server side; the session must not notice.
	sh(t, "docker", "exec", r.container, "pkill", "-f", "sshd-session: dev|sshd: dev")
	r.until("the terminal reports a lost link", func() bool { r.mu.Lock(); defer r.mu.Unlock(); return r.exits["a"].Lost })
	r.until("it reconnects", func() bool { return r.view("box").State == Online })
	ok(t, r.OpenTerminal("b", "box", id, 100, 30))
	r.until("the old screen is back", func() bool { return strings.Contains(r.screen("b"), "mark-42") })

	ok(t, r.WriteTerminal("b", "exit\r"))
	r.until("a normal exit is not a lost link", func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		e, done := r.exits["b"]
		return done && !e.Lost && !e.Failed
	})
	r.Disconnect("box")
	if v := r.view("box"); v.State != Offline {
		t.Errorf("state %s", v.State)
	}
}

func TestFlood(t *testing.T) {
	r := newRig(t)
	ok(t, r.Connect("box"))
	ok(t, r.OpenTerminal("f", "box", "", 80, 24))
	ok(t, r.WriteTerminal("f", "head -c 6000000 /dev/zero | tr '\\0' x; echo END-$((1+1))\r"))
	r.until("all output arrives", func() bool { return strings.Contains(r.screen("f"), "END-2") })
	if n := strings.Count(r.screen("f"), "x"); n < 6000000 {
		t.Errorf("lost output: %d", n)
	}
}

func TestSignIn(t *testing.T) {
	r := newRig(t)
	r.answer = func(p sshx.Prompt) (string, bool) {
		switch p.Kind {
		case "passphrase":
			if strings.HasPrefix(p.Message, "That") {
				return "open sesame", true
			}
			return "wrong", true
		case "password":
			return "lomus-test", true
		}
		return "yes", true
	}
	ok(t, r.Connect("locked"))
	if got := r.kinds(); !slices.Equal(got, []string{"hostkey", "passphrase", "passphrase"}) {
		t.Errorf("prompts %v", got)
	}
	if !strings.Contains(r.asked[0].Message, "ssh-ed25519") {
		t.Errorf("not the key ssh would show: %s", r.asked[0].Message)
	}
	r.asked = nil
	ok(t, r.Connect("pass"))
	if got := r.kinds(); !slices.Equal(got, []string{"password"}) {
		t.Errorf("prompts %v", got)
	}
	// Reconnecting after a drop must not ask again.
	r.asked = nil
	sh(t, "docker", "exec", r.container, "pkill", "-f", "sshd-session: dev|sshd: dev")
	r.until("the drop is noticed", func() bool { return r.view("pass").State == Reconnecting })
	r.until("both are back", func() bool { return r.view("pass").State == Online && r.view("locked").State == Online })
	if got := r.kinds(); len(got) != 0 {
		t.Errorf("asked again: %v", got)
	}
	for _, h := range []string{"inner", "viacmd"} { // jump host, proxy command
		ok(t, r.Connect(h))
		r.until(h+" answers", func() bool { return r.view(h).Snap.Home == "/home/dev" })
	}
}

func TestWrongPasswordAndChangedKey(t *testing.T) {
	r := newRig(t)
	r.answer = func(p sshx.Prompt) (string, bool) {
		if p.Kind == "hostkey" {
			return "no", true
		}
		return "bad", true
	}
	if err := r.Connect("box"); err == nil || !strings.Contains(err.Error(), "not accepted") {
		t.Errorf("refused key: %v", err)
	}
	r.answer = func(p sshx.Prompt) (string, bool) {
		return map[bool]string{true: "yes", false: "bad"}[p.Kind == "hostkey"], true
	}
	if err := r.Connect("pass"); err == nil {
		t.Error("wrong password accepted")
	}
	if v := r.view("pass"); v.State != Offline || v.Error == "" {
		t.Errorf("%+v", v)
	}
	sh(t, "docker", "exec", r.container, "sh", "-c", "rm /etc/ssh/ssh_host_*; ssh-keygen -A; kill -HUP $(pgrep -o sshd)")
	time.Sleep(time.Second)
	if err := r.Connect("box"); err == nil || !strings.Contains(err.Error(), "CHANGED") {
		t.Errorf("changed key: %v", err)
	}
}

func TestFiles(t *testing.T) {
	r := newRig(t)
	ok(t, r.Connect("box"))
	img := bytes.Repeat([]byte{0x89, 'P', 'N', 'G', 0}, 60000)
	p := must[string](t)(r.AttachData("box", "my shot's.png", img))
	if !strings.HasPrefix(p, "/home/dev/.lomus/uploads/") || strings.ContainsAny(p, " '") {
		t.Errorf("path %q", p)
	}
	if got := must[[]byte](t)(r.ReadFile("box", p)); !bytes.Equal(got, img) {
		t.Error("contents differ")
	}
	if mode := sh(t, "docker", "exec", r.container, "stat", "-c", "%a", p); mode != "600" {
		t.Errorf("mode %s", mode)
	}
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", `mkdir -p ~/proj/docs ~/proj/node_modules; echo hi > "$HOME/proj/docs/Read [me] it's.md"; touch ~/proj/node_modules/readme.md; ln -s proj ~/link`)
	hits := must[[]FileEntry](t)(r.FindFiles("box", "~/link", "read [ME] it's"))
	if len(hits) != 1 || hits[0].Dir || !strings.HasSuffix(hits[0].Path, "/docs/Read [me] it's.md") {
		t.Errorf("hits %+v", hits)
	}
	if hits = must[[]FileEntry](t)(r.FindFiles("box", "~/proj", "docs")); len(hits) != 1 || !hits[0].Dir {
		t.Errorf("folder hits %+v", hits)
	}
	l := must[*Listing](t)(r.ListFiles("box", "~"))
	if i := slices.IndexFunc(l.Entries, func(e FileEntry) bool { return e.Name == "link" }); l.Path != "/home/dev" || i < 0 || !l.Entries[i].Dir {
		t.Errorf("listing %+v", l)
	}

	local := filepath.Join(r.dir, "up.txt")
	os.WriteFile(local, []byte("v1"), 0o600)
	must[[]string](t)(r.UploadLocal("box", "/home/dev/proj", []string{local}))
	if _, err := r.UploadLocal("box", "/home/dev/proj", []string{local}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("overwrite: %v", err)
	}
	if _, err := r.ReadFile("box", "/etc/shadow"); err == nil || !strings.Contains(err.Error(), "no permission") {
		t.Errorf("shadow: %v", err)
	}
	down := filepath.Join(r.dir, "down.png")
	ok(t, r.downloadTo("box", p, down))
	if b, _ := os.ReadFile(down); !bytes.Equal(b, img) {
		t.Error("download differs")
	}
}

func TestSettings(t *testing.T) {
	dir := t.TempDir()
	open := func() *App { return New(dir, filepath.Join(dir, "none"), func(string, any) {}) }
	a := open()
	if s := a.GetSettings(); s != (Settings{Zoom: 100, TermSize: 13}) {
		t.Errorf("defaults %+v", s)
	}
	if s := must[Settings](t)(a.SaveSettings(Settings{Zoom: 900, TermSize: 2})); s != (Settings{Zoom: 200, TermSize: 8}) {
		t.Errorf("limits %+v", s)
	}
	must[Settings](t)(a.SaveSettings(Settings{Zoom: 125, TermSize: 15}))
	for i := range 12 {
		a.settings.remember("h", fmt.Sprintf("/srv/%d", i%10)+strings.Repeat("/", i/10), "/home/me")
	}
	b := open()
	if s := b.GetSettings(); s != (Settings{Zoom: 125, TermSize: 15}) {
		t.Errorf("reloaded %+v", s)
	}
	if r := b.settings.Recent["h"]; len(r) != maxRecent || r[0] != "/srv/1" || r[2] != "/srv/9" {
		t.Errorf("recent %v", r)
	}
	b.settings.remember("h", "/home/me/x", "/home/me")
	b.settings.remember("h", "~/x", "/home/me")
	b.settings.remember("h", "/home/me2", "/home/me")
	b.settings.remember("h", "/home/me", "/home/me")
	ok(t, b.ForgetFolder("h", "/srv/1"))
	if r := open().settings.recent("h"); len(r) != maxRecent-1 || r[0] != "/home/me2" || r[1] != "~/x" || r[2] != "/srv/0" {
		t.Errorf("after forgetting: %v", r)
	}
	os.WriteFile(filepath.Join(dir, "settings.json"), []byte("{broken"), 0o600)
	if s := open().GetSettings(); s != (Settings{Zoom: 100, TermSize: 13}) {
		t.Errorf("broken file gave %+v", s)
	}
}

func TestSuggestFolders(t *testing.T) {
	r := newRig(t)
	ok(t, r.Connect("box"))
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", `mkdir -p ~/Projects/api ~/Projects/app ~/.config "$HOME/my docs"; touch ~/Projects/apple; ln -s /srv ~/pro-link`)
	for typed, want := range map[string][]string{
		"":             {"~/my docs", "~/pro-link", "~/Projects"},
		"~/pro":        {"~/pro-link", "~/Projects"},
		"pro":          {"~/pro-link", "~/Projects"},
		"~/Projects/a": {"~/Projects/api", "~/Projects/app"},
		"~/.c":         {"~/.config"},
		"/home/dev/my": {"/home/dev/my docs"},
		"/nope/x":      {},
	} {
		if got := r.SuggestFolders("box", typed); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", typed, got, want)
		}
	}
	id := must[string](t)(r.NewSession("box", "s", "~/my docs", ""))
	if got := r.SuggestFolders("box", "doc"); !slices.Equal(got, []string{"~/my docs"}) {
		t.Errorf("recent: %q", got)
	}
	if v := r.view("box").Recent; !slices.Equal(v, []string{"~/my docs"}) {
		t.Errorf("sidebar: %q", v)
	}
	r.until("it started there", func() bool {
		s := r.view("box").Snap.Sessions
		return len(s) == 1 && s[0].ID == id && s[0].Path == "/home/dev/my docs"
	})
}

func TestSavedHosts(t *testing.T) {
	r := newRig(t)
	ok(t, r.AddHost("", "me@example.test:2222"))
	if r.AddHost("again", "me@example.test:2222") == nil || r.AddHost("x", "-oProxyCommand=id") == nil {
		t.Error("bad host accepted")
	}
	again := New(filepath.Join(r.dir, "cfg"), filepath.Join(r.dir, "config"), func(string, any) {})
	if h := again.Hosts()[1]; h.Name != "me@example.test:2222" || !h.Added {
		t.Errorf("not saved: %+v", h)
	}
	ok(t, r.RemoveHost("me@example.test:2222"))
	if r.Hosts()[1].Added {
		t.Error("not removed")
	}
}

func TestHelperInstall(t *testing.T) {
	r := newRig(t)
	bin := "/home/dev/.lomus/bin"
	version := func() string { return sh(t, "docker", "exec", "-u", "dev", r.container, bin+"/lomus", "version") }

	// An outdated helper is replaced on connecting; nothing else is left behind.
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", "mkdir -p "+bin+"; printf '#!/bin/sh\\necho old\\n' > "+bin+"/lomus; chmod 755 "+bin+"/lomus")
	ok(t, r.Connect("box"))
	first := version()
	if len(first) != 64 {
		t.Fatalf("version %q", first)
	}
	if ls := sh(t, "docker", "exec", r.container, "ls", "-A", bin); ls != "lomus" {
		t.Errorf("left behind: %s", ls)
	}

	// A session outlives the helper file, and starting another puts it back.
	id := must[string](t)(r.NewSession("box", "one", "/tmp", ""))
	sh(t, "docker", "exec", r.container, "rm", bin+"/lomus")
	r.until("the list notices", func() bool { return len(r.view("box").Snap.Sessions) == 0 })
	must[string](t)(r.NewSession("box", "two", "", ""))
	r.until("both are listed", func() bool { return len(r.view("box").Snap.Sessions) == 2 })
	if s := r.view("box").Snap.Sessions[0]; s.ID != id || s.Path != "/tmp" {
		t.Errorf("%+v", s)
	}

	// Usable by hand from any SSH client.
	if out := sh(t, "docker", "exec", "-u", "dev", r.container, bin+"/lomus", "list"); !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Errorf("list: %s", out)
	}

	// Changes arrive well before the regular check, which could hit one by luck but not all.
	for i := range 4 {
		name := fmt.Sprintf("renamed-%d", i)
		sh(t, "docker", "exec", "-u", "dev", r.container, bin+"/lomus", "rename", id, name)
		began := time.Now()
		r.until("the new name shows", func() bool { return r.view("box").Snap.Sessions[0].Name == name })
		if d := time.Since(began); d > 1500*time.Millisecond {
			t.Errorf("took %s", d)
		}
	}
	ok(t, r.OpenTerminal("w", "box", id, 80, 24))
	r.until("attached", func() bool { return r.view("box").Snap.Sessions[0].Attached == 1 })

	// Ending a session ends its terminal cleanly; attaching to it again is a failure.
	exit := func(id string) (e TermExit, done bool) {
		r.mu.Lock()
		defer r.mu.Unlock()
		e, done = r.exits[id]
		return
	}
	ok(t, r.KillSession("box", id))
	r.until("its terminal ends", func() bool { e, done := exit("w"); return done && !e.Lost && !e.Failed })
	ok(t, r.OpenTerminal("w2", "box", id, 80, 24))
	r.until("attaching fails", func() bool { e, done := exit("w2"); return done && e.Failed })

	// A remote command that hangs does not hang Lomus.
	conn := must[sshx.Link](t)(r.live("box"))
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	began := time.Now()
	if _, err := conn.Script(ctx, "sleep 60 & wait"); !errors.Is(err, context.DeadlineExceeded) || time.Since(began) > 5*time.Second {
		t.Errorf("hung command: %v after %s", err, time.Since(began))
	}

	// A host that cannot run it says why, and stays usable for files.
	sh(t, "docker", "exec", "-u", "fishy", r.container, "sh", "-c", "mkdir -p ~/.lomus; touch ~/.lomus/bin")
	ok(t, r.Connect("fish"))
	r.until("the reason is shown", func() bool { return strings.Contains(r.view("fish").Error, "could not install") })
	must[*Listing](t)(r.ListFiles("fish", "~"))
	if _, err := r.NewSession("fish", "x", "", ""); err == nil || !strings.Contains(err.Error(), "could not install") {
		t.Errorf("new session: %v", err)
	}
}
