// Package helper carries the program that runs sessions on hosts, built for
// each kind of host. Run "go generate ./internal/helper" to build it.
package helper

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"fmt"
	"io"
	"strings"
	"sync"
)

//go:generate go run ./build

//go:embed all:dist
var dist embed.FS

// windowsDist holds the Windows builds, which only Lomus for Windows needs.
var windowsDist = dist

// Helper is one build. Version is the SHA-256 of the unpacked program.
type Helper struct {
	Gzip    []byte
	Version string
}

// Unpack returns the program itself.
func (h *Helper) Unpack() ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(h.Gzip))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

var (
	mu    sync.Mutex
	cache = map[string]*Helper{}
)

var arches = map[string]string{"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}

// Versions lists the versions of every build.
func Versions() ([]string, error) {
	var out []string
	for _, u := range []string{"Linux x86_64", "Linux aarch64", "Darwin x86_64", "Darwin arm64"} {
		h, err := For(u)
		if err != nil {
			return nil, err
		}
		out = append(out, h.Version)
	}
	return out, nil
}

// For picks the build for a host from what "uname -sm" prints there.
func For(uname string) (*Helper, error) {
	system, machine, _ := strings.Cut(strings.TrimSpace(uname), " ")
	system = strings.ToLower(system)
	arch := arches[machine]
	if system != "linux" && system != "darwin" && system != "windows" || arch == "" {
		return nil, fmt.Errorf("Lomus sessions need a 64-bit Intel or ARM host running Linux or macOS; this one is %q", uname) //nolint:staticcheck // shown as is
	}
	files, name := dist, "dist/lomus-"+system+"-"+arch+".gz"
	if system == "windows" {
		files, name = windowsDist, "distwin/lomus-"+system+"-"+arch+".gz"
	}
	mu.Lock()
	defer mu.Unlock()
	if h := cache[name]; h != nil {
		return h, nil
	}
	b, err := files.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("this build of Lomus has no session helper; run go generate ./internal/helper")
	}
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, r); err != nil {
		return nil, err
	}
	cache[name] = &Helper{Gzip: b, Version: fmt.Sprintf("%x", sum.Sum(nil))}
	return cache[name], nil
}
