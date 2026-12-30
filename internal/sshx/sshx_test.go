package sshx

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestConfigHosts(t *testing.T) {
	dir := t.TempDir()
	inc := filepath.Join(dir, "extra.conf")
	os.WriteFile(inc, []byte("Host gpu\n  HostName 10.0.0.9\n"), 0o600)
	main := filepath.Join(dir, "config")
	os.WriteFile(main, []byte("# c\nHost api web *.corp !bad\n Include \""+inc+"\"\nhost=db # note\nHost api\nMatch host x\nHost *\nHost -oProxyCommand=evil\n"), 0o600)
	if got, want := ConfigHosts(main), []string{"api", "web", "gpu", "db"}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestValidTarget(t *testing.T) {
	for _, ok := range []string{"api", "me@10.0.0.1", "me@host.example:2222", "me@[::1]:22"} {
		if ValidTarget(ok) != nil {
			t.Errorf("%q should be valid", ok)
		}
	}
	for _, bad := range []string{"", "-oProxyCommand=x", "a b", "a;b", "$(x)", "a\nb"} {
		if ValidTarget(bad) == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestParseResolved(t *testing.T) {
	r := parseResolved("api", "hostname 10.1.1.1\nport 2200\nuser dev\nproxyjump none\nidentitiesonly yes\nidentityfile ~/.ssh/%r_key\nuserknownhostsfile /a /b\nglobalknownhostsfile /g\n")
	if r.ProxyJump != "" || !r.IdentityOnly || r.Port != "2200" {
		t.Errorf("%+v", r)
	}
	if want := filepath.Join(HomeDir(), ".ssh", "dev_key"); r.IdentityFiles[0] != want {
		t.Errorf("identity %s", r.IdentityFiles[0])
	}
	if !reflect.DeepEqual(r.KnownHosts, []string{"/a", "/b", "/g"}) {
		t.Errorf("known hosts %v", r.KnownHosts)
	}
}

func TestQuote(t *testing.T) {
	if got := Quote(`it's $x`); got != `'it'\''s $x'` {
		t.Error(got)
	}
}
