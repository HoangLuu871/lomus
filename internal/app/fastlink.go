package app

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"lomus/internal/agents"
	"lomus/internal/helper"
	"lomus/internal/hostlink"
	"lomus/internal/sshx"
)

// fastLink sends what it can through one open conversation with the helper,
// and falls back to separate SSH channels when there is none.
type fastLink struct {
	*sshx.Conn

	mu    sync.Mutex
	talk  *hostlink.Client
	tried time.Time
}

// start looks at the helper on the host and begins the conversation if it is
// the right version, all in one command. ok is false if it is not.
func (l *fastLink) start(ctx context.Context) (ok bool, err error) {
	versions, err := helper.Versions()
	if err != nil {
		return false, err
	}
	in, out, err := l.Start(ctx, `sh -c 'v=$(`+agents.Helper+` version 2>/dev/null); case "$v" in `+strings.Join(versions, "|")+`) echo ready; exec `+agents.Helper+` link;; esac; echo no'`)
	if err != nil {
		return false, err
	}
	stop := context.AfterFunc(ctx, func() { in.Close() })
	r := bufio.NewReader(out)
	line, err := r.ReadString('\n')
	if !stop() {
		return false, ctx.Err()
	}
	if strings.TrimSpace(line) != "ready" {
		in.Close()
		return false, err
	}
	l.mu.Lock()
	l.talk = hostlink.NewClient(r, in)
	l.mu.Unlock()
	return true, nil
}

// client is the conversation, or nil. One that ended is started again now and then.
func (l *fastLink) client() *hostlink.Client {
	l.mu.Lock()
	t := l.talk
	if t != nil && !t.Closed() {
		l.mu.Unlock()
		return t
	}
	again := time.Since(l.tried) > 30*time.Second
	if again {
		l.tried = time.Now()
	}
	l.mu.Unlock()
	if again {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
			defer cancel()
			_, _ = l.start(ctx)
		}()
	}
	return nil
}

func (l *fastLink) Script(ctx context.Context, script string) (string, error) {
	if c := l.client(); c != nil {
		// Not repeated if the link breaks: it may have run already.
		return c.Script(ctx, script)
	}
	return l.Conn.Script(ctx, script)
}

// talkTo returns the conversation with a host, if there is one.
func (a *App) talkTo(target string) *hostlink.Client {
	if conn, err := a.live(target); err == nil {
		switch l := conn.(type) {
		case *fastLink:
			return l.client()
		case *nativeLink:
			return l.talk
		}
	}
	return nil
}

// fellBack says whether an error means SFTP should be tried instead.
func fellBack(err error) bool {
	return errors.Is(err, hostlink.ErrClosed) || errors.Is(err, hostlink.ErrTooBig) || errors.Is(err, context.DeadlineExceeded)
}
