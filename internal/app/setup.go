package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"lomus/internal/agents"
	"lomus/internal/helper"
	"lomus/internal/sshx"
)

const installTimeout = 3 * time.Minute // the helper is about 2 MB

// ensureHelper puts this version of the session helper on a host if it is not
// there yet. Sessions already running keep the version they started with.
func ensureHelper(ctx context.Context, conn sshx.Link) (err error) {
	ctx, cancel := context.WithTimeout(ctx, installTimeout)
	defer cancel()
	if _, ok := conn.(*nativeLink); ok {
		return ensureNativeHelper()
	}
	l, fast := conn.(*fastLink)
	if fast && l.client() == nil {
		if ok, err := l.start(ctx); ok || ctx.Err() != nil {
			return err
		}
		defer func() {
			if err == nil {
				_, _ = l.start(ctx)
			}
		}()
	}
	check := func() (string, string, error) {
		out, err := conn.Script(ctx, "uname -sm\n[ ! -x "+agents.Helper+" ] || "+agents.Helper+" version 2>&1\nexit 0\n")
		system, version, _ := strings.Cut(strings.TrimSpace(out), "\n")
		return system, version, err
	}
	system, version, err := check()
	if err != nil {
		return fmt.Errorf("could not check this host: %w", err)
	}
	h, err := helper.For(system)
	if err != nil {
		return err
	}
	if version == h.Version {
		return nil
	}
	tmp := `"$HOME/.lomus/bin/.new-` + randomHex(6) + `"`
	err = conn.Send(ctx, `sh -c 'umask 077; mkdir -p "$HOME/.lomus/bin" && gzip -dc > `+tmp+` && chmod 700 `+tmp+` && mv -f `+tmp+` `+agents.Helper+` || { rm -f `+tmp+`; exit 1; }'`, bytes.NewReader(h.Gzip))
	if err != nil {
		return fmt.Errorf("could not install the session helper in ~/.lomus/bin: %w", err)
	}
	if _, version, err = check(); err != nil {
		return err
	}
	if version != h.Version {
		if len(version) > 200 {
			version = version[:200]
		}
		return errors.New("the session helper in ~/.lomus/bin does not run on this host: " + version)
	}
	return nil
}
