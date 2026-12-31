package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"lomus/internal/agents"
	"lomus/internal/helper"
	"lomus/internal/hostlink"
	"lomus/internal/session"
	"lomus/internal/sshx"
	"lomus/internal/winpty"
)

// Everything else that Lomus does on a host is a sh script. Windows has no
// sh, so this file does the same in Go for this computer. Paths are written
// with "/", as in "C:/Users/me", so that the window needs to know only one kind.

// native says whether a host is this computer, running Windows.
func native(target string) bool { return runtime.GOOS == "windows" && target == localTarget }

// nativeLink is the link to this computer on Windows.
type nativeLink struct {
	sshx.Link
	talk *hostlink.Client // reads files and folders without SFTP
}

func newNativeLink(l sshx.Link) *nativeLink {
	ours, theirs := net.Pipe()
	go func() { _ = hostlink.Serve(theirs, theirs); theirs.Close() }()
	return &nativeLink{l, hostlink.NewClient(ours, ours)}
}

var driveRe = regexp.MustCompile(`^[A-Za-z]:(/|$)`)

// nativePath tidies a path that a person may have typed. "/" holds the drives.
func nativePath(p string) string {
	p = strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	if rest := strings.TrimPrefix(p, "/"); driveRe.MatchString(rest) {
		p = rest
	}
	if len(p) == 2 && driveRe.MatchString(p) {
		p += "/" // "C:" alone means the folder that some program was in
	}
	return p
}

// sftpPath writes a Windows path the way SFTP does. Other paths stay as they are.
func sftpPath(p string) string {
	if driveRe.MatchString(p) {
		return "/" + p
	}
	return p
}

func isAbs(p string) bool { return path.IsAbs(p) || driveRe.MatchString(p) }

// join keeps the two slashes at the start of a network folder, unlike path.Join.
func join(dir, name string) string { return strings.TrimSuffix(dir, "/") + "/" + name }

// drives lists the drives as folders.
func drives() *Listing {
	l := &Listing{Path: "/", Entries: []FileEntry{}}
	for c := 'A'; c <= 'Z'; c++ {
		if fi, err := os.Stat(string(c) + `:\`); err == nil {
			l.Entries = append(l.Entries, FileEntry{Name: string(c) + ":", Path: string(c) + ":/", Dir: true, Modified: fi.ModTime().Unix()})
		}
	}
	return l
}

func nativeHelperPath() string {
	return filepath.Join(sshx.HomeDir(), ".lomus", "bin", "lomus.exe")
}

// ensureNativeHelper puts the session helper on this computer. It is a program
// of its own, as sessions must go on when Lomus is closed or updated.
func ensureNativeHelper() error {
	h, err := helper.For("Windows " + runtime.GOARCH)
	if err != nil {
		return err
	}
	file := nativeHelperPath()
	if b, err := os.ReadFile(file); err == nil && fmt.Sprintf("%x", sha256.Sum256(b)) == h.Version {
		return nil
	}
	if err := installNativeHelper(file, h); err != nil {
		return fmt.Errorf("could not install the session helper in %s: %w", filepath.Dir(file), err)
	}
	return nil
}

func installNativeHelper(file string, h *helper.Helper) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := h.Unpack()
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, ".new-"+randomHex(6)+".exe")
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, b, 0o700); err != nil {
		return err
	}
	// Windows does not replace a program that sessions still run, but does rename it.
	old, _ := filepath.Glob(filepath.Join(dir, ".old-*.exe"))
	for _, f := range old {
		_ = os.Remove(f) // fails while in use
	}
	aside := filepath.Join(dir, ".old-"+randomHex(6)+".exe")
	if err := os.Rename(file, aside); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, file); err != nil {
		_ = os.Rename(aside, file)
		return err
	}
	_ = os.Remove(aside)
	return nil
}

// nativeHelper does what the session helper does when called on a host.
func nativeHelper(args ...string) (string, error) {
	switch {
	case args[0] == "new" && len(args) == 4:
		agent, shell := args[3], ""
		if isShell(agent) {
			agent, shell = "", agent
		}
		return session.NewWith(nativeHelperPath(), args[1], args[2], agent, shell)
	case args[0] == "rename" && len(args) == 3:
		return "", session.Rename(args[1], args[2])
	case args[0] == "kill" && len(args) == 2:
		return "", session.Kill(args[1])
	}
	return "", fmt.Errorf("cannot %s here", args[0])
}

func nativeProbe() (agents.Snapshot, error) { return agents.Look() }

func isShell(id string) bool {
	return slices.ContainsFunc(winpty.Shells(), func(s winpty.Shell) bool { return s.ID == id })
}

// Shells lists the shells to choose from on a host. It is empty where the
// login shell is used.
func (a *App) Shells(target string) []winpty.Shell {
	if native(target) {
		return winpty.Shells()
	}
	return []winpty.Shell{}
}

var skipped = []string{"node_modules", ".git", ".venv", "__pycache__"}

// nativeFind is FindFiles. pattern is a lower-case path.Match pattern.
func nativeFind(ctx context.Context, dir, pattern string) ([]FileEntry, error) {
	root, err := filepath.EvalSymlinks(filepath.FromSlash(sshx.ExpandHome(nativePath(dir))))
	if err != nil {
		return nil, friendly(dir, err)
	}
	if _, err := path.Match(pattern, ""); err != nil {
		return nil, errors.New("this search has a [ or \\ that does not belong there")
	}
	hits := []FileEntry{}
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if p == root {
			return err
		}
		if err != nil {
			return nil // a folder that may not be read
		}
		if slices.Contains(skipped, d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if ok, _ := path.Match(pattern, strings.ToLower(d.Name())); ok {
			rel, _ := filepath.Rel(root, p)
			hits = append(hits, FileEntry{Name: filepath.ToSlash(rel), Path: filepath.ToSlash(p), Dir: d.IsDir()})
			if len(hits) == maxHits {
				return filepath.SkipAll
			}
		}
		return nil
	})
	if errors.Is(err, context.DeadlineExceeded) && len(hits) == 0 {
		return nil, errors.New("the search took too long; open a smaller folder and try again")
	}
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		return nil, err
	}
	return hits, nil
}

// git runs git in dir, reading at most limit bytes of what it prints.
func git(ctx context.Context, dir, in string, limit int64, args ...string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = filepath.FromSlash(dir)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = strings.NewReader(in)
	sshx.HideWindow(cmd)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	var b bytes.Buffer
	n, err := io.Copy(&b, io.LimitReader(out, limit))
	if n == limit {
		cancel() // enough
		_ = cmd.Wait()
		return b.String(), nil
	}
	return b.String(), errors.Join(err, cmd.Wait())
}

const maxGitOutput = 64 << 20

// nativeGitStatus prints what the script in GitStatus does.
func nativeGitStatus(ctx context.Context, dir string) (string, error) {
	dir = sshx.ExpandHome(nativePath(dir))
	root, err := git(ctx, dir, "", maxGitOutput, "rev-parse", "--show-toplevel")
	if root = strings.TrimSpace(root); err != nil || root == "" {
		return "", ctx.Err() // no git, or no repository
	}
	status, err := git(ctx, dir, "", maxGitOutput, "status", "--porcelain=v1", "-z", "-b", "--untracked-files=normal")
	if err != nil {
		return "", err
	}
	items, _ := os.ReadDir(filepath.FromSlash(dir))
	names := ""
	for _, it := range items {
		names += it.Name() + "\x00"
	}
	ignored, _ := git(ctx, dir, names, maxGitOutput, "check-ignore", "-z", "--stdin") // fails if there are none
	return root + "\x00" + status + "\x01\x00" + ignored, nil
}

// nativeGitDiff prints what the script in GitDiff does.
func nativeGitDiff(ctx context.Context, file, old string) (string, error) {
	file, old = nativePath(file), nativePath(old)
	dir := path.Dir(file)
	for { // a deleted file's folder may be gone too
		if fi, err := os.Stat(filepath.FromSlash(dir)); err == nil && fi.IsDir() {
			break
		}
		if up := path.Dir(dir); up != dir {
			dir = up
			continue
		}
		return "", fmt.Errorf("%s does not exist", dir)
	}
	base, err := git(ctx, dir, "", maxGitOutput, "rev-parse", "-q", "--verify", "HEAD")
	if err != nil { // no commits yet
		if base, err = git(ctx, dir, "", maxGitOutput, "hash-object", "-t", "tree", "--stdin"); err != nil {
			return "", err
		}
	}
	base = strings.TrimSpace(base)
	around := "-U1000000"
	if f, err := os.Open(filepath.FromSlash(file)); err == nil {
		if moreLines(f, wholeFile) {
			around = "-U3"
		}
		f.Close()
	}
	diff := func(args ...string) (string, error) {
		return git(ctx, dir, "", maxDiffBytes, append([]string{"--literal-pathspecs", "-c", "core.quotePath=false", "diff",
			"--no-color", "--no-ext-diff", "--no-textconv", around}, args...)...)
	}
	if old != "" {
		root, err := git(ctx, dir, "", maxGitOutput, "rev-parse", "--show-toplevel")
		if err != nil {
			return "", err
		}
		return diff(base+":"+strings.TrimPrefix(old, strings.TrimSpace(root)+"/"), "--", file)
	}
	_, tracked := git(ctx, dir, "", maxGitOutput, "--literal-pathspecs", "ls-files", "--error-unmatch", "--", file)
	_, before := git(ctx, dir, "", maxGitOutput, "cat-file", "-e", base+":./"+path.Base(file))
	if tracked == nil || before == nil {
		return diff(base, "--", file)
	}
	out, err := diff("--no-index", "--", "/dev/null", file)
	if out != "" {
		err = nil // this kind fails if there is a difference
	}
	return out, err
}

// moreLines says whether r has more than n lines.
func moreLines(r io.Reader, n int) bool {
	buf := make([]byte, 64<<10)
	for {
		k, err := r.Read(buf)
		if n -= bytes.Count(buf[:k], []byte{'\n'}); n < 0 {
			return true
		}
		if err != nil {
			return false
		}
	}
}

var typedSpecial = regexp.MustCompile(`[^A-Za-z0-9_%+=:./\p{L}\p{N}-]`)

// nativeTypedPaths writes paths so that PowerShell, cmd, bash and agents all
// understand them. Names on Windows never have a double quote in them.
func nativeTypedPaths(paths []string) []string {
	out := make([]string, len(paths))
	for i, p := range paths {
		p = filepath.ToSlash(p)
		if typedSpecial.MatchString(p) {
			q := `"`
			if strings.ContainsAny(p, "$`") && !strings.Contains(p, "'") { // PowerShell and bash would fill these in
				q = "'"
			}
			p = q + p + q
		}
		out[i] = p
	}
	return out
}
