package app

import (
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// slowLink forwards to addr, holding everything back by delay each way.
func slowLink(t *testing.T, addr string, delay time.Duration) string {
	l := must[net.Listener](t)(net.Listen("tcp", "127.0.0.1:0"))
	t.Cleanup(func() { l.Close() })
	type piece struct {
		at time.Time
		b  []byte
	}
	pipe := func(dst, src net.Conn) {
		q := make(chan piece, 10000)
		go func() {
			defer close(q)
			for {
				b := make([]byte, 32<<10)
				n, err := src.Read(b)
				if n > 0 {
					q <- piece{time.Now().Add(delay), b[:n]}
				}
				if err != nil {
					return
				}
			}
		}()
		for p := range q {
			time.Sleep(time.Until(p.at))
			if _, err := dst.Write(p.b); err != nil {
				break
			}
		}
		dst.Close()
		src.Close()
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				time.Sleep(2 * delay) // the TCP handshake
				s, err := net.Dial("tcp", addr)
				if err != nil {
					c.Close()
					return
				}
				go pipe(s, c)
				pipe(c, s)
			}()
		}
	}()
	return l.Addr().String()
}

// TestSlowLink measures, and guards against needless round trips on a far-away host.
func TestSlowLink(t *testing.T) {
	r := newRig(t)
	const trip = 100 * time.Millisecond
	_, port, _ := net.SplitHostPort(slowLink(t, "127.0.0.1:"+r.port(), trip/2))
	f := must[*os.File](t)(os.OpenFile(filepath.Join(r.dir, "config"), os.O_APPEND|os.O_WRONLY, 0))
	_, _ = io.WriteString(f, "Host far\n  HostName 127.0.0.1\n  Port "+port+"\n  User dev\n  IdentityAgent none\n  UserKnownHostsFile "+r.dir+"/known2\n  GlobalKnownHostsFile none\n  IdentityFile "+r.dir+"/plain\n")
	f.Close()
	r.Hosts()
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", `mkdir -p ~/links ~/many && cd ~/links && for i in $(seq 20); do ln -s ~/many l$i; done; cd ~/many && for i in $(seq 1000); do : > f$i; done`)
	timed := func(what string, trips float64, f func()) {
		began := time.Now()
		f()
		took := float64(time.Since(began)) / float64(trip)
		t.Logf("%-28s %5.1f round trips", what, took)
		if trips > 0 && took > trips {
			t.Errorf("%s took %.1f round trips, want at most %.1f", what, took, trips)
		}
	}
	timed("first connect, with install", 0, func() { ok(t, r.Connect("far")) })
	r.until("sessions are known", func() bool { return r.view("far").Snap.Home != "" })
	r.Disconnect("far")
	r.ConnectQuietly("pass")
	if v := r.view("pass"); v.State != Offline || v.Error != "" {
		t.Errorf("a host that needs a password: %+v", v)
	}
	timed("connect", 12, func() {
		go r.Connect("far")
		for r.view("far").State != Online {
			time.Sleep(5 * time.Millisecond)
		}
	})
	timed("then sessions", 2.5, func() {
		for r.view("far").Snap.Home == "" {
			time.Sleep(5 * time.Millisecond)
		}
	})
	list := func(dir string) func() { return func() { must[*Listing](t)(r.ListFiles("far", dir)) } }
	timed("first folder", 2.5, list("~"))
	timed("next folder", 2.5, list("~"))
	timed("20 links", 2.5, list("~/links"))
	timed("1000 files", 2.5, list("~/many"))
	timed("git status", 2.5, func() { must[*GitStatus](t)(r.GitStatus("far", "~")) })
}
