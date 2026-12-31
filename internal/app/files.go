package app

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"lomus/internal/sshx"
)

const (
	maxPreview = 25 << 20
	smallFile  = 1 << 20 // larger ones would hold up the shared link
	maxUpload  = 200 << 20
	maxHits    = 300
)

// FileEntry is one item in a folder.
type FileEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	Dir      bool   `json:"dir"`
	Size     int64  `json:"size"`
	Modified int64  `json:"modified"` // unix seconds
}

// Listing is a folder and its contents.
type Listing struct {
	Path    string      `json:"path"`
	Entries []FileEntry `json:"entries"`
}

func (a *App) files(target string) (*sftp.Client, error) {
	conn, err := a.live(target)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	h, err := a.find(target)
	if err != nil {
		a.mu.Unlock()
		return nil, err
	}
	c := h.sftp
	a.mu.Unlock()
	if c != nil {
		return c, nil
	}
	c, err = conn.SFTP()
	if err != nil {
		return nil, fmt.Errorf("this host does not offer file access (SFTP): %w", err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if h.sftp != nil { // another call got here first
		go c.Close()
		return h.sftp, nil
	}
	if h.conn == conn {
		h.sftp = c
	}
	return c, nil
}

// remotePath makes p absolute; "~" is the home folder, where SFTP starts.
func remotePath(c *sftp.Client, p string) (string, error) {
	switch {
	case p == "" || p == "~":
		p = "."
	case strings.HasPrefix(p, "~/"):
		p = "./" + p[2:]
	}
	return c.RealPath(sftpPath(p))
}

// quotePath makes a path one sh word, with "~" as the home folder.
func quotePath(p string) string {
	if p == "" || p == "~" {
		return `"$HOME"`
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return `"$HOME"/` + sshx.Quote(rest)
	}
	return sshx.Quote(p)
}

// ListFiles lists a folder, folders first.
func (a *App) ListFiles(target, dir string) (*Listing, error) {
	if native(target) {
		if dir = nativePath(dir); dir == "/" {
			return drives(), nil
		}
	}
	if t := a.talkTo(target); t != nil {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		defer cancel()
		real, items, err := t.List(ctx, cmp.Or(dir, "~"))
		if err == nil {
			l := &Listing{Path: real, Entries: make([]FileEntry, len(items))}
			for i, e := range items {
				l.Entries[i] = FileEntry{e.Name, join(real, e.Name), e.Dir, e.Size, e.Modified}
			}
			l.sort()
			return l, nil
		}
		if !fellBack(err) {
			return nil, friendly(dir, err)
		}
	}
	c, err := a.files(target)
	if err != nil {
		return nil, err
	}
	dir, err = remotePath(c, dir)
	if err != nil {
		return nil, err
	}
	infos, err := c.ReadDir(dir)
	if err != nil {
		return nil, friendly(dir, err)
	}
	if native(target) {
		dir = nativePath(dir)
	}
	l := &Listing{Path: dir, Entries: make([]FileEntry, 0, len(infos))}
	for _, fi := range infos {
		p := join(dir, fi.Name())
		if fi.Mode()&os.ModeSymlink != 0 {
			if t, err := c.Stat(sftpPath(p)); err == nil {
				l.Entries = append(l.Entries, FileEntry{fi.Name(), p, t.IsDir(), t.Size(), t.ModTime().Unix()})
				continue
			}
		}
		l.Entries = append(l.Entries, FileEntry{fi.Name(), p, fi.IsDir(), fi.Size(), fi.ModTime().Unix()})
	}
	l.sort()
	return l, nil
}

func (l *Listing) sort() {
	sort.Slice(l.Entries, func(i, j int) bool {
		x, y := l.Entries[i], l.Entries[j]
		if x.Dir != y.Dir {
			return x.Dir
		}
		return strings.ToLower(x.Name) < strings.ToLower(y.Name)
	})
}

// FindFiles searches below dir for names containing query. "*" and "?" work as wildcards.
func (a *App) FindFiles(target, dir, query string) ([]FileEntry, error) {
	conn, err := a.live(target)
	if err != nil {
		return nil, err
	}
	pattern := strings.NewReplacer(`\`, `\\`, `[`, `\[`).Replace(strings.TrimSpace(query))
	if pattern == "" {
		return []FileEntry{}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if native(target) {
		return nativeFind(ctx, dir, strings.ToLower("*"+pattern+"*"))
	}
	// The trailing slash follows a symlinked folder. "d " / "f " tell folders from files.
	out, err := conn.Script(ctx, fmt.Sprintf(`cd %s && pwd -P || exit 1
find . \( -name node_modules -o -name .git -o -name .venv -o -name __pycache__ \) -prune -o -iname %s \( -type d -exec printf 'd %%s\n' {} \; -o -exec printf 'f %%s\n' {} \; \) 2>/dev/null | head -n %d
exit 0
`, quotePath(dir), sshx.Quote("*"+pattern+"*"), maxHits))
	if errors.Is(err, context.DeadlineExceeded) {
		if out == "" {
			return nil, errors.New("the search took too long; open a smaller folder and try again")
		}
	} else if err != nil {
		return nil, err
	}
	hits := []FileEntry{}
	dir, out, _ = strings.Cut(out, "\n")
	for _, line := range strings.Split(out, "\n") {
		kind, rel, ok := strings.Cut(line, " ")
		if rel = strings.TrimPrefix(rel, "./"); !ok || rel == "." || rel == "" {
			continue
		}
		hits = append(hits, FileEntry{Name: rel, Path: path.Join(dir, rel), Dir: kind == "d"})
	}
	return hits, nil
}

// ReadFile returns a file's contents for the viewer.
func (a *App) ReadFile(target, p string) ([]byte, error) {
	if t := a.talkTo(target); t != nil {
		ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
		defer cancel()
		b, err := t.Read(ctx, p, smallFile)
		if err == nil {
			return b, nil
		}
		if !fellBack(err) {
			return nil, friendly(p, err)
		}
	}
	c, err := a.files(target)
	if err != nil {
		return nil, err
	}
	name, p := p, sftpPath(p)
	fi, err := c.Stat(p)
	if err != nil {
		return nil, friendly(name, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path.Base(p))
	}
	if fi.Size() > maxPreview {
		return nil, fmt.Errorf("%s is %d MB, too large to preview; download it instead", path.Base(p), fi.Size()>>20)
	}
	f, err := c.Open(p)
	if err != nil {
		return nil, friendly(name, err)
	}
	defer f.Close()
	var b bytes.Buffer
	if _, err := io.Copy(&b, io.LimitReader(f, maxPreview)); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// AttachData uploads pasted data (an image, usually) and returns its path on the host.
func (a *App) AttachData(target, name string, data []byte) (string, error) {
	return a.upload(target, "", name, bytes.NewReader(data))
}

// UploadLocal sends files from this computer. With dir empty they go to
// Lomus's own upload folder, for handing to an agent.
func (a *App) UploadLocal(target, dir string, paths []string) ([]string, error) {
	if target == localTarget && dir == "" {
		return typedPaths(paths), nil // already here
	}
	var out []string
	for _, p := range paths {
		remote, err := a.uploadOne(target, dir, p)
		if err != nil {
			return out, err
		}
		out = append(out, remote)
	}
	return out, nil
}

func (a *App) uploadOne(target, dir, local string) (string, error) {
	fi, err := os.Stat(local)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return "", fmt.Errorf("%s is a folder; only files can be uploaded", fi.Name())
	}
	if fi.Size() > maxUpload {
		return "", fmt.Errorf("%s is over the %d MB upload limit", fi.Name(), maxUpload>>20)
	}
	f, err := os.Open(local)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return a.upload(target, dir, filepath.Base(local), f)
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func (a *App) upload(target, dir, name string, r io.Reader) (string, error) {
	c, err := a.files(target)
	if err != nil {
		return "", err
	}
	if dir = sftpPath(dir); dir == "" {
		home, err := c.RealPath(".")
		if err != nil {
			return "", err
		}
		dir = path.Join(home, ".lomus", "uploads")
		if err := c.MkdirAll(dir); err != nil {
			return "", fmt.Errorf("could not create %s: %w", dir, err)
		}
		_ = c.Chmod(dir, 0o700)
		// No spaces or quotes, so agents recognise the path when it is pasted.
		clean := strings.Trim(unsafeChars.ReplaceAllString(name, "-"), "-.")
		if len(clean) > 80 {
			clean = clean[len(clean)-80:]
		}
		name = time.Now().Format("20060102-150405") + "-" + randomHex(2) + "-" + clean
	}
	dest := path.Join(dir, path.Base(name))
	// O_EXCL: never replace a file that is already there.
	f, err := c.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		if _, serr := c.Lstat(dest); serr == nil {
			return "", fmt.Errorf("%s already exists in that folder", path.Base(dest))
		}
		return "", friendly(dest, err)
	}
	_ = c.Chmod(dest, 0o600)
	_, err = f.ReadFrom(r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = c.Remove(dest)
		return "", fmt.Errorf("upload failed: %w", err)
	}
	if native(target) {
		dest = nativePath(dest)
	}
	return dest, nil
}

// downloadTo copies a remote file to a path on this computer.
func (a *App) downloadTo(target, remote, local string) error {
	c, err := a.files(target)
	if err != nil {
		return err
	}
	src, err := c.Open(sftpPath(remote))
	if err != nil {
		return friendly(remote, err)
	}
	defer src.Close()
	tmp, err := os.CreateTemp(filepath.Dir(local), ".lomus-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = src.WriteTo(tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	return os.Rename(tmp.Name(), local)
}

func friendly(p string, err error) error {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("%s does not exist", p)
	case errors.Is(err, os.ErrPermission):
		return fmt.Errorf("no permission to open %s", p)
	}
	return fmt.Errorf("%s: %w", p, err)
}
