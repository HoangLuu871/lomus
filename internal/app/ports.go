package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// PortView is a port of a host that is reachable on this computer.
type PortView struct {
	Remote string `json:"remote"` // a port on the host, or address:port of something it can reach
	Local  int    `json:"local"`
	Error  string `json:"error"`
}

// FoundPort is a port something on a host listens on.
type FoundPort struct {
	Remote string `json:"remote"`
	Name   string `json:"name"` // the program, if the host tells
}

type forward struct {
	Remote string `json:"remote"`
	Local  int    `json:"local"`

	ln    net.Listener // nil while the host is offline, or if the port is taken
	conns map[net.Conn]bool
	err   string
}

// ports is what forwards.json holds, plus what is open. Its lock may be taken
// while App.mu is held, never the other way round.
type ports struct {
	mu    sync.Mutex
	path  string
	hosts map[string][]*forward
	up    map[string]bool // hosts whose ports should be open
}

func loadPorts(configDir string) *ports {
	p := &ports{path: filepath.Join(configDir, "forwards.json"), hosts: map[string][]*forward{}, up: map[string]bool{}}
	if b, err := os.ReadFile(p.path); err == nil {
		_ = json.Unmarshal(b, &p.hosts)
	}
	if p.hosts == nil {
		p.hosts = map[string][]*forward{}
	}
	return p
}

func (p *ports) views(target string) []PortView {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []PortView{}
	for _, f := range p.hosts[target] {
		out = append(out, PortView{f.Remote, f.Local, f.err})
	}
	return out
}

// close stops listening. Browsers and the like lose their connections.
func (f *forward) close() {
	if f.ln != nil {
		f.ln.Close()
	}
	for c := range f.conns {
		c.Close()
	}
	f.ln, f.conns, f.err = nil, nil, ""
}

// start lets a host's ports be opened.
func (p *ports) start(target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.up[target] = true
}

// down closes a host's ports until it is connected again.
func (p *ports) down(target string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.up, target)
	for _, f := range p.hosts[target] {
		f.close()
	}
}

// remove forgets a forwarded port, or all of a host's if local is 0.
func (p *ports) remove(target string, local int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.hosts[target] = slices.DeleteFunc(p.hosts[target], func(f *forward) bool {
		gone := local == 0 || f.Local == local
		if gone {
			f.close()
		}
		return gone
	})
	if len(p.hosts[target]) == 0 {
		delete(p.hosts, target)
	}
	return writeJSON(p.path, p.hosts)
}

// used says whether Lomus itself has plans for a port on this computer.
func (p *ports) used(local int) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, list := range p.hosts {
		if slices.ContainsFunc(list, func(f *forward) bool { return f.Local == local }) {
			return true
		}
	}
	return false
}

// listenLocal opens a port that only this computer can reach.
func listenLocal(port int) (net.Listener, error) {
	taken := fmt.Errorf("port %d is already in use on this computer", port)
	// Some systems let us listen beside a program that has the port on every
	// address, which would hide that program. So see whether anything answers.
	for _, ip := range []string{"127.0.0.1", "::1"} {
		if c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(port)), 200*time.Millisecond); err == nil {
			c.Close()
			return nil, taken
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if errors.Is(err, os.ErrPermission) {
		return nil, fmt.Errorf("port %d needs administrator rights on this computer. Use one above 1023", port)
	}
	if err != nil {
		return nil, taken
	}
	return ln, nil
}

// parsePort reads a port number a person typed.
func parsePort(s string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 1 || n > 65535 {
		return 0, errors.New("a port is a number from 1 to 65535")
	}
	return n, nil
}

var hostName = regexp.MustCompile(`^(\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9._-]+)$`)

// parseRemote reads "3000" or "database:5432". The host itself is left out.
func parseRemote(s string) (remote string, port int, err error) {
	s = strings.TrimSpace(s)
	i := strings.LastIndex(s, ":")
	if port, err = parsePort(s[i+1:]); err != nil {
		return "", 0, err
	}
	if i < 0 || slices.Contains([]string{"", "localhost", "127.0.0.1", "[::1]"}, s[:i]) {
		return strconv.Itoa(port), port, nil
	}
	if !hostName.MatchString(s[:i]) {
		return "", 0, errors.New("enter a port, such as 3000, or an address and port, such as database:5432")
	}
	return s[:i] + ":" + strconv.Itoa(port), port, nil
}

// ForwardPort makes a port of a host reachable at the same port on this
// computer, or the next free one. It returns that port. local may name another.
// It lasts until StopPort, also over reconnects and restarts of Lomus.
func (a *App) ForwardPort(target, remote, local string) (int, error) {
	remote, port, err := parseRemote(remote)
	if err != nil {
		return 0, err
	}
	if _, err := a.live(target); err != nil {
		return 0, err
	}
	if target == localTarget {
		return 0, errors.New("ports of this computer are here already")
	}
	for _, v := range a.ports.views(target) {
		if v.Remote == remote {
			return 0, fmt.Errorf("port %s is already forwarded, to localhost:%d", remote, v.Local)
		}
	}
	var ln net.Listener
	if strings.TrimSpace(local) != "" {
		if port, err = parsePort(local); err != nil {
			return 0, err
		}
		if a.ports.used(port) {
			return 0, fmt.Errorf("port %d is already used for another forwarded port", port)
		}
		if ln, err = listenLocal(port); err != nil {
			return 0, err
		}
	} else {
		if port < 1024 {
			port += 8000 // low ports need administrator rights on many systems
		}
		for last := min(port+20, 65535); ; port++ {
			if !a.ports.used(port) {
				if ln, err = listenLocal(port); err == nil {
					break
				}
			}
			if port >= last {
				return 0, errors.New("no free port nearby on this computer. Choose one yourself")
			}
		}
	}

	p := a.ports
	p.mu.Lock()
	if !p.up[target] {
		p.mu.Unlock()
		ln.Close()
		return 0, errors.New("the host was disconnected")
	}
	f := &forward{Remote: remote, Local: port, ln: ln, conns: map[net.Conn]bool{}}
	p.hosts[target] = append(p.hosts[target], f)
	err = writeJSON(p.path, p.hosts)
	p.mu.Unlock()
	go a.serve(target, f, ln)
	a.changed()
	return port, err
}

// StopPort stops forwarding to a port on this computer, and forgets it.
func (a *App) StopPort(target string, local int) error {
	err := a.ports.remove(target, local)
	a.changed()
	return err
}

// OpenPorts opens those of a host's ports that are not open, such as after another program let go of one.
func (a *App) OpenPorts(target string) {
	p := a.ports
	p.mu.Lock()
	var closed []*forward
	if p.up[target] {
		for _, f := range p.hosts[target] {
			if f.ln == nil {
				closed = append(closed, f)
			}
		}
	}
	p.mu.Unlock()
	for _, f := range closed {
		ln, err := listenLocal(f.Local)
		p.mu.Lock()
		switch {
		case !p.up[target] || f.ln != nil || !slices.Contains(p.hosts[target], f): // changed meanwhile
			if ln != nil {
				ln.Close()
			}
		case err != nil:
			f.err = err.Error()
		default:
			f.ln, f.conns, f.err = ln, map[net.Conn]bool{}, ""
			go a.serve(target, f, ln)
		}
		p.mu.Unlock()
	}
	a.changed()
}

func (a *App) serve(target string, f *forward, ln net.Listener) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go a.carry(target, f, ln, c)
	}
}

// carry passes one connection on to the host.
func (a *App) carry(target string, f *forward, ln net.Listener, c net.Conn) {
	defer c.Close()
	p := a.ports
	// keep registers a connection to be closed with the port. It fails if that already happened.
	keep := func(c net.Conn) bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		if f.ln != ln {
			return false
		}
		f.conns[c] = true
		return true
	}
	forget := func(c net.Conn) {
		p.mu.Lock()
		delete(f.conns, c)
		p.mu.Unlock()
	}
	if !keep(c) {
		return
	}
	defer forget(c)

	far, err := a.reach(target, f.Remote)
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	p.mu.Lock()
	news := f.ln == ln && f.err != msg
	if news {
		f.err = msg
	}
	p.mu.Unlock()
	if news {
		a.changed()
	}
	if err != nil {
		return
	}
	defer far.Close()
	if !keep(far) {
		return
	}
	defer forget(far)

	done := make(chan struct{})
	go func() { pass(far, c); close(done) }()
	pass(c, far)
	<-done
}

// pass copies until the sender is done, then says so to the receiver, which may still answer.
func pass(to, from net.Conn) {
	_, err := io.Copy(to, from)
	if w, ok := to.(interface{ CloseWrite() error }); ok && err == nil {
		_ = w.CloseWrite()
		return
	}
	to.Close()
	from.Close()
}

// reach connects to a port as seen from a host.
func (a *App) reach(target, remote string) (net.Conn, error) {
	link, err := a.live(target)
	if err != nil {
		return nil, err
	}
	d, ok := link.(interface {
		DialContext(ctx context.Context, network, addr string) (net.Conn, error)
	})
	if !ok {
		return nil, errors.New("this host cannot forward ports")
	}
	addr := remote
	if !strings.Contains(remote, ":") {
		addr = "localhost:" + remote // the server tries IPv4 and IPv6
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	c, err := d.DialContext(ctx, "tcp", addr)
	var refused *ssh.OpenChannelError
	switch {
	case errors.As(err, &refused) && refused.Reason == ssh.Prohibited:
		return nil, errors.New("the server does not allow port forwarding (see AllowTcpForwarding in its sshd_config)")
	case errors.As(err, &refused):
		return nil, fmt.Errorf("nothing answers on port %s on the server", remote)
	case errors.Is(err, context.DeadlineExceeded):
		return nil, fmt.Errorf("port %s on the server did not answer", remote)
	}
	return c, err
}

// ss and lsof name the programs, but only the user's own unless they are root.
const portsScript = `PATH=$PATH:/usr/sbin:/sbin
if command -v ss >/dev/null 2>&1; then ss -ltnp 2>/dev/null
elif [ -r /proc/net/tcp ]; then cat /proc/net/tcp /proc/net/tcp6 2>/dev/null
else lsof -nP -iTCP -sTCP:LISTEN 2>/dev/null; fi
true`

// ListPorts finds what listens on a host, the user's own programs first.
func (a *App) ListPorts(target string) ([]FoundPort, error) {
	conn, err := a.live(target)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	out, err := conn.Script(ctx, portsScript)
	if err != nil {
		return nil, err
	}
	return parsePorts(out), nil
}

var ssName = regexp.MustCompile(`users:\(\("([^"]+)"`)

func parsePorts(out string) []FoundPort {
	type found struct {
		FoundPort
		port int
	}
	list := []found{}
	for _, line := range strings.Split(out, "\n") {
		w := strings.Fields(line)
		addr, name := "", ""
		switch {
		case len(w) >= 5 && w[0] == "LISTEN": // ss
			addr = w[3]
			if m := ssName.FindStringSubmatch(line); m != nil {
				name = m[1]
			}
		case len(w) >= 10 && w[len(w)-1] == "(LISTEN)": // lsof
			addr, name = w[len(w)-2], w[0]
		case len(w) >= 4 && w[3] == "0A": // /proc/net/tcp
			ip, port, _ := strings.Cut(w[1], ":")
			n, err := strconv.ParseUint(port, 16, 16)
			if err != nil || strings.Trim(ip, "0") != "" && !strings.HasSuffix(ip, "0100007F") && ip != "00000000000000000000000001000000" {
				continue // listens on one network address only
			}
			addr = "localhost:" + strconv.FormatUint(n, 10)
		default:
			continue
		}
		i := strings.LastIndex(addr, ":")
		if i < 0 {
			continue
		}
		host, _, _ := strings.Cut(strings.TrimPrefix(addr[:i], "[::ffff:"), "%")
		if slices.Contains([]string{"*", "0.0.0.0", "[::]", "::", "::1", "127.0.0.1]"}, host) {
			host = "localhost"
		}
		remote, port, err := parseRemote(host + addr[i:])
		if err != nil || port == 22 || port == 53 {
			continue
		}
		if k := slices.IndexFunc(list, func(f found) bool { return f.Remote == remote }); k >= 0 {
			list[k].Name = cmp.Or(list[k].Name, name)
			continue
		}
		list = append(list, found{FoundPort{remote, name}, port})
	}
	slices.SortStableFunc(list, func(a, b found) int {
		if (a.Name == "") != (b.Name == "") {
			return strings.Compare(b.Name, a.Name)
		}
		return a.port - b.port
	})
	res := make([]FoundPort, len(list))
	for i, f := range list {
		res[i] = f.FoundPort
	}
	return res
}
