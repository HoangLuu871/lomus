// Package app is what the window talks to: hosts, sessions, terminals and files.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"lomus/internal/agents"
	"lomus/internal/session"
	"lomus/internal/sshx"
)

const (
	pollEvery     = 3 * time.Second
	probeTimeout  = 15 * time.Second
	keepaliveWait = 10 * time.Second
	maxRetries    = 20
)

// Host states.
const (
	Offline      = "offline"
	Connecting   = "connecting"
	Online       = "online"
	Reconnecting = "reconnecting"
)

// HostView is one row of the sidebar.
type HostView struct {
	Target string          `json:"target"`
	Name   string          `json:"name"`
	Added  bool            `json:"added"` // saved in Lomus rather than in ~/.ssh/config
	Local  bool            `json:"local"` // this computer
	State  string          `json:"state"`
	Error  string          `json:"error"`
	Snap   agents.Snapshot `json:"snap"`
	Recent []string        `json:"recent"` // folders sessions were started in, latest first
	Ports  []PortView      `json:"ports"`  // forwarded to this computer
}

type host struct {
	view   HostView
	conn   sshx.Link
	sftp   *sftp.Client
	cancel context.CancelFunc // ends the connection and its retries
	poke   chan struct{}
	setup  string // why sessions cannot run on this host, if they cannot
}

type savedHost struct {
	Name   string `json:"name"`
	Target string `json:"target"`
}

// App is bound to the frontend.
type App struct {
	emit       func(name string, data any)
	configPath string
	sshConfig  string
	override   string // the -F argument for ssh, if any
	secrets    *sshx.Secrets
	settings   *settings
	spaces     *workspaces
	windows    windows
	updates    *updates
	ports      *ports

	mu    sync.Mutex
	hosts []*host
	saved []savedHost
	last  []HostView

	termMu sync.Mutex
	terms  map[string]*term

	askMu sync.Mutex
	asks  map[string]chan answer
}

type answer struct {
	value string
	ok    bool
}

// New creates the app. emit sends an event to the window. sshConfig replaces
// ~/.ssh/config if it is not empty.
func New(configDir, sshConfig string, emit func(string, any)) *App {
	path := sshConfig
	if path == "" {
		path = filepath.Join(sshx.HomeDir(), ".ssh", "config")
	}
	a := &App{emit: emit, configPath: filepath.Join(configDir, "hosts.json"), sshConfig: path, override: sshConfig,
		secrets: sshx.NewSecrets(), settings: loadSettings(configDir), spaces: loadWorkspaces(configDir), terms: map[string]*term{}, asks: map[string]chan answer{}}
	a.ports = loadPorts(configDir)
	a.updates = newUpdates(os.Getenv("LOMUS_UPDATE_URL"), emit)
	a.windows = windows{open: a.openWindow, focus: focusWindow}
	if b, err := os.ReadFile(a.configPath); err == nil {
		_ = json.Unmarshal(b, &a.saved)
	}
	a.loadHosts()
	return a
}

// loadHosts merges ~/.ssh/config and saved hosts, keeping live ones as they are.
func (a *App) loadHosts() {
	fromConfig := sshx.ConfigHosts(a.sshConfig)
	a.mu.Lock()
	defer a.mu.Unlock()
	old := map[string]*host{}
	for _, h := range a.hosts {
		old[h.view.Target] = h
	}
	var next []*host
	add := func(name, target string, added bool) {
		if slices.ContainsFunc(next, func(h *host) bool { return h.view.Target == target }) {
			return
		}
		h := old[target]
		if h == nil {
			h = &host{view: HostView{Target: target, State: Offline, Snap: emptySnap()}, poke: make(chan struct{}, 1)}
		}
		delete(old, target)
		h.view.Name, h.view.Added = name, added
		next = append(next, h)
	}
	add(localName(), localTarget, false)
	next[0].view.Local = true
	for _, s := range a.saved {
		add(s.Name, s.Target, true)
	}
	for _, t := range fromConfig {
		add(t, t, false)
	}
	for _, h := range old { // gone from the config but still in use
		if h.view.State != Offline {
			next = append(next, h)
		}
	}
	a.hosts = next
}

func emptySnap() agents.Snapshot {
	return agents.Snapshot{Sessions: []agents.Session{}}
}

// Hosts returns every known host, re-reading the SSH config.
func (a *App) Hosts() []HostView {
	a.loadHosts()
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.viewsLocked()
}

func (a *App) viewsLocked() []HostView {
	out := make([]HostView, len(a.hosts))
	for i, h := range a.hosts {
		out[i] = h.view
		out[i].Recent = a.settings.recent(h.view.Target)
		out[i].Ports = a.ports.views(h.view.Target)
	}
	return out
}

func (a *App) changed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.viewsLocked()
	if reflect.DeepEqual(v, a.last) {
		return
	}
	a.last = v
	a.emit("hosts", v)
}

func (a *App) find(target string) (*host, error) {
	for _, h := range a.hosts {
		if h.view.Target == target {
			return h, nil
		}
	}
	return nil, fmt.Errorf("unknown host %q", target)
}

func (a *App) live(target string) (sshx.Link, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h, err := a.find(target)
	if err != nil {
		return nil, err
	}
	if h.conn == nil {
		return nil, fmt.Errorf("%s is not connected", h.view.Name)
	}
	return h.conn, nil
}

// AddHost saves a host in Lomus. ~/.ssh/config is never modified.
func (a *App) AddHost(name, target string) error {
	name, target = strings.TrimSpace(name), strings.TrimPrefix(strings.TrimSpace(target), "ssh ")
	if err := sshx.ValidTarget(target); err != nil {
		return err
	}
	if name == "" {
		name = target
	}
	a.mu.Lock()
	if _, err := a.find(target); err == nil {
		a.mu.Unlock()
		return fmt.Errorf("%s is already in the list", target)
	}
	a.saved = append(a.saved, savedHost{Name: name, Target: target})
	err := a.saveLocked()
	a.mu.Unlock()
	a.loadHosts()
	a.changed()
	return err
}

// RemoveHost forgets a host that was added in Lomus.
func (a *App) RemoveHost(target string) error {
	a.Disconnect(target)
	a.mu.Lock()
	a.saved = slices.DeleteFunc(a.saved, func(s savedHost) bool { return s.Target == target })
	err := errors.Join(a.saveLocked(), a.ports.remove(target, 0))
	a.mu.Unlock()
	a.loadHosts()
	a.changed()
	return err
}

func (a *App) saveLocked() error { return writeJSON(a.configPath, a.saved) }

// Connect opens the connection and keeps it open until Disconnect.
func (a *App) Connect(target string) error { return a.connect(target, a.ask) }

// ConnectQuietly connects without asking anything. A host that needs a
// password, say, stays offline until the user connects to it.
func (a *App) ConnectQuietly(target string) {
	_ = a.connect(target, neverAsk)
}

func neverAsk(context.Context, sshx.Prompt) (string, error) { return "", sshx.ErrNeedsUser }

func (a *App) connect(target string, ask sshx.Asker) error {
	a.mu.Lock()
	h, err := a.find(target)
	if err != nil {
		a.mu.Unlock()
		return err
	}
	if h.cancel != nil {
		a.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.view.State, h.view.Error = Connecting, ""
	a.mu.Unlock()
	a.changed()

	conn, err := a.dial(ctx, &sshx.Dialer{Ask: ask, Secrets: a.secrets, ConfigFile: a.override}, target)
	if err != nil {
		if ctx.Err() != nil {
			return nil // the user cancelled
		}
		if errors.Is(err, sshx.ErrNeedsUser) {
			a.Disconnect(target)
			return err
		}
		a.finish(h, ctx, err)
		return err
	}
	if !a.setConn(h, ctx, conn) {
		conn.Close()
		return nil // disconnected meanwhile
	}
	go a.watch(ctx, h, conn)
	return nil
}

// Disconnect closes the connection. Sessions on the host keep running.
func (a *App) Disconnect(target string) {
	a.mu.Lock()
	h, err := a.find(target)
	if err != nil || h.cancel == nil {
		a.mu.Unlock()
		return
	}
	h.cancel()
	conn := h.conn
	a.resetLocked(h, "")
	a.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
	a.changed()
}

func (a *App) resetLocked(h *host, msg string) {
	a.ports.down(h.view.Target)
	h.cancel, h.conn, h.sftp = nil, nil, nil
	h.view.State, h.view.Error, h.view.Snap = Offline, msg, emptySnap()
}

// finish marks h offline, unless a newer connection already took over.
func (a *App) finish(h *host, ctx context.Context, err error) {
	a.mu.Lock()
	if ctx.Err() == nil {
		h.cancel()
		a.resetLocked(h, err.Error())
	}
	a.mu.Unlock()
	a.changed()
}

// setConn puts a new connection into use, once the host is ready to run sessions.
func (a *App) setConn(h *host, ctx context.Context, conn sshx.Link) bool {
	setup := ""
	if err := ensureHelper(ctx, conn); err != nil {
		setup = err.Error()
	}
	a.mu.Lock()
	ok := ctx.Err() == nil
	if ok {
		h.conn, h.sftp, h.setup = conn, nil, setup
		h.view.State, h.view.Error = Online, setup
		a.ports.start(h.view.Target)
	}
	a.mu.Unlock()
	if ok {
		a.OpenPorts(h.view.Target)
	}
	a.changed()
	return ok
}

// watch polls a host, and reconnects with growing pauses when the link drops.
func (a *App) watch(ctx context.Context, h *host, conn sshx.Link) {
	for {
		dead := make(chan struct{})
		go func() { _ = conn.Wait(); close(dead) }()
		a.pollUntilDead(ctx, h, conn, dead)
		conn.Close()
		if ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		if ctx.Err() == nil {
			h.conn, h.sftp = nil, nil
			h.view.State = Reconnecting
		}
		a.mu.Unlock()
		a.changed()

		quiet := &sshx.Dialer{Secrets: a.secrets, ConfigFile: a.override, Ask: neverAsk}
		var err error
		for try := 0; ; try++ {
			select {
			case <-ctx.Done():
				return
			case <-time.After(min(time.Second<<min(try, 5), 30*time.Second)):
			}
			conn, err = a.dial(ctx, quiet, h.view.Target)
			if err == nil {
				break
			}
			if errors.Is(err, sshx.ErrNeedsUser) || try >= maxRetries {
				a.finish(h, ctx, err)
				return
			}
		}
		if !a.setConn(h, ctx, conn) {
			conn.Close()
			return
		}
	}
}

func (a *App) pollUntilDead(ctx context.Context, h *host, conn sshx.Link, dead <-chan struct{}) {
	go a.followChanges(h, conn, dead)
	for tick := 0; ; tick++ {
		pctx, cancel := context.WithTimeout(ctx, probeTimeout)
		snap, err := probe(pctx, conn)
		cancel()
		a.mu.Lock()
		if h.conn == conn {
			if err == nil {
				h.view.Snap, h.view.Error = snap, h.setup
			} else if ctx.Err() == nil {
				h.view.Error = "Could not read sessions: " + err.Error()
			}
		}
		a.mu.Unlock()
		a.changed()
		if (err != nil || tick%5 == 4) && !conn.Alive(keepaliveWait) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-dead:
			return
		case <-h.poke:
		case <-time.After(pollEvery):
		}
	}
}

func probe(ctx context.Context, conn sshx.Link) (agents.Snapshot, error) {
	if _, ok := conn.(*nativeLink); ok {
		return nativeProbe()
	}
	mark := "lomus-" + randomHex(8)
	out, err := conn.Script(ctx, agents.ProbeScript(mark))
	if err != nil {
		return agents.Snapshot{}, err
	}
	return agents.ParseProbe(out, mark), nil
}

// followChanges polls the host as soon as its helper reports a change.
func (a *App) followChanges(h *host, conn sshx.Link, dead <-chan struct{}) {
	poke := func() {
		select {
		case h.poke <- struct{}{}:
		default:
		}
	}
	for {
		if _, ok := conn.(*nativeLink); ok {
			_ = agents.Watch(dead, func() error { poke(); return nil })
		} else {
			_ = conn.Lines(`sh -c 'exec `+agents.Helper+` watch'`, func(string) { poke() })
		}
		select {
		case <-dead:
			return
		case <-time.After(5 * time.Second): // the helper was missing or was replaced
		}
	}
}

// refresh polls a host now rather than at the next tick.
func (a *App) refresh(target string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if h, err := a.find(target); err == nil {
		select {
		case h.poke <- struct{}{}:
		default:
		}
	}
}

// ask shows a prompt in the window and waits for Answer.
func (a *App) ask(ctx context.Context, p sshx.Prompt) (string, error) {
	id := randomHex(8)
	ch := make(chan answer, 1)
	a.askMu.Lock()
	a.asks[id] = ch
	a.askMu.Unlock()
	defer func() {
		a.askMu.Lock()
		delete(a.asks, id)
		a.askMu.Unlock()
	}()
	a.emit("prompt", map[string]any{"id": id, "prompt": p})
	select {
	case ans := <-ch:
		if !ans.ok {
			return "", errors.New("sign-in cancelled")
		}
		return ans.value, nil
	case <-ctx.Done():
		a.emit("prompt:gone", id)
		return "", ctx.Err()
	}
}

// Answer replies to a prompt. ok=false cancels the connection attempt.
func (a *App) Answer(id, value string, ok bool) {
	a.askMu.Lock()
	defer a.askMu.Unlock()
	if ch := a.asks[id]; ch != nil {
		delete(a.asks, id)
		ch <- answer{value, ok}
	}
}

var nameRe = regexp.MustCompile(`^[\p{L}\p{N}_-][\p{L}\p{N}_ -]{0,63}$`)

func checkName(name string) error {
	if !nameRe.MatchString(name) {
		return errors.New("session names can use letters, numbers, spaces, - and _")
	}
	return nil
}

// helper runs the session helper on a host.
func (a *App) helper(target string, args ...string) (string, error) {
	conn, err := a.live(target)
	if err != nil {
		return "", err
	}
	if native(target) {
		defer a.refresh(target)
		return nativeHelper(args...)
	}
	line := "exec " + agents.Helper
	for _, s := range args {
		line += " " + sshx.Quote(s)
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	defer a.refresh(target)
	return conn.Script(ctx, pathSetup+line+"\n")
}

// pathSetup covers tools installed where non-login shells do not look.
const pathSetup = `PATH="$PATH:/opt/homebrew/bin:/usr/local/bin:$HOME/.local/bin"; export PATH` + "\n"

// NewSession starts a session in dir and an agent in it. agent may be empty,
// or one of Shells.
// The agent is typed into the shell, so quitting it leaves a usable session behind.
func (a *App) NewSession(target, name, dir, agent string) (string, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	switch agents.Kind(agent) {
	case "", agents.Claude, agents.Codex, agents.Pi:
	default:
		if native(target) && isShell(agent) {
			break
		}
		return "", fmt.Errorf("unknown agent %q", agent)
	}
	conn, err := a.live(target)
	if err != nil {
		return "", err
	}
	if err := ensureHelper(context.Background(), conn); err != nil {
		return "", err
	}
	home := ""
	a.mu.Lock()
	if h, err := a.find(target); err == nil {
		h.setup, home = "", h.view.Snap.Home
	}
	a.mu.Unlock()
	if dir = strings.TrimSpace(dir); native(target) {
		dir = nativePath(dir)
	}
	out, err := a.helper(target, "new", name, dir, agent)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(out)
	if !session.ValidID(id) {
		return "", fmt.Errorf("unexpected reply from the host: %q", id)
	}
	a.settings.remember(target, dir, home)
	a.changed()
	return id, nil
}

// RenameSession renames a session.
func (a *App) RenameSession(target, id, name string) error {
	if !session.ValidID(id) {
		return errors.New("bad session id")
	}
	if err := checkName(name); err != nil {
		return err
	}
	_, err := a.helper(target, "rename", id, name)
	return err
}

// KillSession ends a session and everything running in it.
func (a *App) KillSession(target, id string) error {
	if !session.ValidID(id) {
		return errors.New("bad session id")
	}
	_, err := a.helper(target, "kill", id)
	return err
}

// shutdown drops all connections when the app quits.
func (a *App) shutdown() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, h := range a.hosts {
		if h.cancel != nil {
			h.cancel()
		}
		if h.conn != nil {
			h.conn.Close()
		}
	}
}

// ServiceShutdown is called by Wails on exit.
func (a *App) ServiceShutdown() error { a.shutdown(); return nil }

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
