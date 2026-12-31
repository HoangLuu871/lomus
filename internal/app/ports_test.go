package app

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseRemote(t *testing.T) {
	for in, want := range map[string]string{"3000": "3000", " localhost:3000 ": "3000", "127.0.0.1:80": "80", "db.lan:5432": "db.lan:5432", "[fe80::1]:80": "[fe80::1]:80"} {
		if got, _, err := parseRemote(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0", "65536", "web", "a b:80", "http://x:80", "x:"} {
		if got, _, err := parseRemote(in); err == nil {
			t.Errorf("%q was read as %q", in, got)
		}
	}
}

func TestParsePorts(t *testing.T) {
	for name, c := range map[string]struct {
		out  string
		want []FoundPort
	}{
		"ss": {`State  Recv-Q Send-Q Local Address:Port Peer Address:PortProcess
LISTEN 0      4096   127.0.0.53%lo:53     0.0.0.0:*
LISTEN 0      128          0.0.0.0:22     0.0.0.0:*
LISTEN 0      244        127.0.0.1:5432   0.0.0.0:*
LISTEN 0      511                *:3000         *:*    users:(("node",pid=4,fd=18))
LISTEN 0      511             [::]:5432      [::]:*
LISTEN 0      511      10.0.0.5:8080   0.0.0.0:*
LISTEN 0      511            [::1]:24678     [::]:*    users:(("node",pid=4,fd=20))`,
			[]FoundPort{{"3000", "node"}, {"24678", "node"}, {"5432", ""}, {"10.0.0.5:8080", ""}}},
		"lsof": {`COMMAND   PID USER   FD   TYPE             DEVICE SIZE/OFF NODE NAME
python3 95 me    3u  IPv4 0x1      0t0  TCP 127.0.0.1:8000 (LISTEN)
node    96 me   13u  IPv6 0x2      0t0  TCP *:3000 (LISTEN)`, []FoundPort{{"3000", "node"}, {"8000", "python3"}}},
		"proc": {`  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 0100007F:0BB8 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 1 1
   1: 0100007F:9999 0100007F:0BB8 01 00000000:00000000 00:00000000 00000000  1000        0 1 1
   2: 00000000000000000000000001000000:1F90 00000000000000000000000000000000:0000 0A 0:0 0:0 0 1000 0 1`, []FoundPort{{"3000", ""}, {"8080", ""}}},
		"nothing": {"", []FoundPort{}},
	} {
		if got := parsePorts(c.out); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}

// talk sends a line to a port on this computer and returns the answer.
func talk(port int, line string) (string, error) {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprintln(c, line)
	_ = c.(*net.TCPConn).CloseWrite() // the answer comes after our end is closed
	b, err := io.ReadAll(c)
	return strings.TrimSpace(string(b)), err
}

func TestForwardPort(t *testing.T) {
	r := newRig(t)
	const answer = `use IO::Socket::INET; $s = IO::Socket::INET->new(LocalAddr=>"127.0.0.1", LocalPort=>$ARGV[0], Listen=>5, ReuseAddr=>1) or die; while ($c = $s->accept) { local $/; $l = <$c>; print $c "got $l"; close $c }`
	sh(t, "docker", "exec", "-d", "-u", "dev", r.container, "perl", "-e", answer, "18391")
	if _, err := r.ForwardPort("box", "18391", ""); err == nil {
		t.Error("forwarded without a connection")
	}
	ok(t, r.Connect("box"))
	r.until("the port is found", func() bool {
		l, err := r.ListPorts("box")
		return err == nil && reflect.DeepEqual(l, []FoundPort{{"18391", ""}})
	})

	// The same port is taken here, so the next one is used.
	busy, err := net.Listen("tcp", "127.0.0.1:18391")
	ok(t, err)
	local := must[int](t)(r.ForwardPort("box", "18391", ""))
	if local <= 18391 || local > 18411 {
		t.Errorf("local port %d", local)
	}
	if got, err := talk(local, "hello"); got != "got hello" {
		t.Errorf("answer %q, %v", got, err)
	}
	if _, err := r.ForwardPort("box", "localhost:18391", ""); err == nil {
		t.Error("forwarded the same port twice")
	}
	if _, err := r.ForwardPort("box", "80", "18391"); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Errorf("a port in use: %v", err)
	}
	busy.Close()

	// Nothing listens there yet: that is shown, and goes away once it does.
	other := must[int](t)(r.ForwardPort("box", "18392", ""))
	_, _ = talk(other, "x")
	shown := func() string {
		for _, p := range r.view("box").Ports {
			if p.Local == other {
				return p.Error
			}
		}
		return "gone"
	}
	r.until("the failure is shown", func() bool { return strings.Contains(shown(), "nothing answers") })
	sh(t, "docker", "exec", "-d", "-u", "dev", r.container, "perl", "-e", answer, "18392")
	r.until("it works after all", func() bool { got, _ := talk(other, "y"); return got == "got y" })
	if e := shown(); e != "" {
		t.Errorf("still shown: %s", e)
	}

	// The connection drops and comes back by itself.
	sh(t, "docker", "exec", r.container, "pkill", "-f", "sshd-session: dev|sshd: dev")
	r.until("it reconnects", func() bool { got, _ := talk(local, "again"); return got == "got again" })

	// An open connection ends with the port.
	c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", other))
	ok(t, err)
	defer c.Close()
	time.Sleep(200 * time.Millisecond)
	ok(t, r.StopPort("box", other))
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := bufio.NewReader(c).ReadByte(); err != nil && strings.Contains(err.Error(), "timeout") {
		t.Error("a stopped port kept its connection")
	}
	if _, err := talk(other, "x"); err == nil {
		t.Error("a stopped port still answers")
	}

	r.Disconnect("box")
	if _, err := talk(local, "x"); err == nil {
		t.Error("the port answers while the host is offline")
	}

	// A new start of Lomus knows the port and opens it with the connection.
	again := New(r.dir+"/cfg", r.dir+"/config", r.onEvent)
	t.Cleanup(func() { again.Disconnect("box") })
	ok(t, again.Connect("box"))
	r.until("the port is back", func() bool { got, _ := talk(local, "back"); return got == "got back" })
}
