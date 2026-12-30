package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/updater"
	"github.com/wailsapp/wails/v3/pkg/updater/providers/github"
)

var updateNames = []string{"Lomus-mac.dmg", "Lomus-mac.zip", "Lomus-windows-x64-installer.exe", "Lomus-windows-x64.zip",
	"lomus-linux-x64.deb", "lomus-linux-x64.AppImage", "lomus-linux-arm64.AppImage", "SHA256SUMS"}

// fakeReleases serves one release. sums is the content of its checksum file.
func fakeReleases(t *testing.T, version, file, sums string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/"+repository+"/releases/latest", func(w http.ResponseWriter, _ *http.Request) {
		var assets []map[string]any
		for i, n := range updateNames {
			assets = append(assets, map[string]any{"id": i, "name": n, "size": len(file), "url": srv.URL + "/file/" + n})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v" + version, "assets": assets})
	})
	mux.HandleFunc("/file/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "SHA256SUMS") {
			fmt.Fprint(w, sums)
			return
		}
		fmt.Fprint(w, file)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func sumsOf(file string) string {
	var b strings.Builder
	for _, n := range updateNames {
		fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256([]byte(file)), n)
	}
	return b.String()
}

func testUpdates(url string) (*updates, *[]UpdateStatus) {
	var seen []UpdateStatus
	u := newUpdates(url, func(_ string, v any) { seen = append(seen, v.(UpdateStatus)) })
	u.replaceable = func() bool { return true }
	return u, &seen
}

func TestCheckForUpdate(t *testing.T) {
	for version, want := range map[string]string{"99.0.0": UpdateAvailable, Version: UpdateNone, "0.0.1": UpdateNone} {
		u, _ := testUpdates(fakeReleases(t, version, "x", sumsOf("x")).URL)
		u.check(false)
		if s := u.status; s.State != want || s.Error != "" || want == UpdateAvailable && (s.Latest != version || !strings.HasSuffix(s.Page, "/v"+version)) {
			t.Errorf("with %s released: %+v, want %q", version, s, want)
		}
	}
}

func TestCheckFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer srv.Close()
	u, _ := testUpdates(srv.URL)
	if u.check(true); u.status.State != UpdateUnknown || u.status.Error != "" {
		t.Errorf("a quiet check said %+v", u.status)
	}
	if u.check(false); u.status.State != UpdateUnknown || !strings.Contains(u.status.Error, "too many requests") {
		t.Errorf("a check said %+v", u.status)
	}
}

func TestInstallUpdate(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the test file is not an archive")
	}
	const file = "not really an app"
	cases := []struct{ name, sums, want string }{
		{"wrong checksum", sumsOf("something else"), "digest"},
		{"no checksum", "", "no checksum"},
	}
	for _, c := range cases {
		u, _ := testUpdates(fakeReleases(t, "99.0.0", file, c.sums).URL)
		u.check(false)
		if err := u.install(); err != nil {
			t.Fatal(err)
		}
		if s := u.status; s.State != UpdateAvailable || !strings.Contains(strings.ToLower(s.Error), c.want) {
			t.Errorf("%s: %+v", c.name, s)
		}
		if u.engine.DownloadedPath() != "" {
			t.Errorf("%s: the file was kept", c.name)
		}
	}

	u, _ := testUpdates(fakeReleases(t, "99.0.0", file, sumsOf(file)).URL)
	u.replaceable = func() bool { return false }
	u.check(false)
	if !u.status.Manual {
		t.Error("a copy that cannot replace itself was not marked")
	}
	if _ = u.install(); u.status.State == UpdateReady || u.engine.DownloadedPath() != "" {
		t.Errorf("it was installed anyway: %+v", u.status)
	}
}

func TestInstallBeforeCheck(t *testing.T) {
	u, _ := testUpdates("http://127.0.0.1:1")
	if u.install() == nil {
		t.Error("installed without a new version")
	}
}

func TestUpdateFile(t *testing.T) {
	var files []github.ReleaseAsset
	for _, n := range updateNames {
		files = append(files, github.ReleaseAsset{Name: n})
	}
	for on, want := range map[[2]string]string{
		{"darwin", "arm64"}: "Lomus-mac.zip", {"darwin", "amd64"}: "Lomus-mac.zip", {"windows", "amd64"}: "Lomus-windows-x64.zip",
		{"linux", "amd64"}: "lomus-linux-x64.AppImage", {"linux", "arm64"}: "lomus-linux-arm64.AppImage",
	} {
		if i := updateFile(updater.CheckRequest{Platform: on[0], Arch: on[1]}, files); i != slices.Index(updateNames, want) {
			t.Errorf("%v: got file %d, want %s", on, i, want)
		}
	}
	if i := updateFile(updater.CheckRequest{Platform: "windows", Arch: "arm64"}, files); i != -1 {
		t.Errorf("picked %s for Windows on ARM", updateNames[i])
	}
}

// The packages carry the version too, and an old one there would offer the same update forever.
func TestVersionEverywhere(t *testing.T) {
	for _, f := range []string{"config.yml", "linux/nfpm/nfpm.yaml", "darwin/Info.plist", "darwin/Info.dev.plist", "windows/info.json",
		"windows/nsis/wails_tools.nsh", "windows/wails.exe.manifest"} {
		b, err := os.ReadFile(filepath.Join("../../build", f))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), Version) {
			t.Errorf("build/%s has another version than %s", f, Version)
		}
	}
}
