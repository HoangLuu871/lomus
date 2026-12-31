// Command build compiles the session helper for every supported kind of host.
// It is run by "go generate ./internal/helper".
package main

import (
	"bytes"
	"compress/gzip"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

func main() {
	tmp, err := os.MkdirTemp("", "lomus-helper")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	var wg sync.WaitGroup
	for _, t := range [][2]string{{"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}, {"windows", "arm64"}} {
		wg.Go(func() {
			name := "lomus-" + t[0] + "-" + t[1]
			out := filepath.Join(tmp, name)
			cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", out, "lomus/cmd/lomus-host")
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+t[0], "GOARCH="+t[1], "GOFLAGS=")
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				log.Fatalf("%s: %v", name, err)
			}
			b, err := os.ReadFile(out)
			if err != nil {
				log.Fatal(err)
			}
			var z bytes.Buffer
			w, _ := gzip.NewWriterLevel(&z, gzip.BestCompression)
			_, _ = w.Write(b)
			_ = w.Close()
			dir := "dist"
			if t[0] == "windows" {
				dir = "distwin"
			}
			if err := os.WriteFile(filepath.Join(dir, name+".gz"), z.Bytes(), 0o644); err != nil {
				log.Fatal(err)
			}
		})
	}
	wg.Wait()
}
