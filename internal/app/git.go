package app

import (
	"context"
	"errors"
	"path"
	"regexp"
	"strconv"
	"strings"

	"lomus/internal/sshx"
)

// GitChange is a file that differs from the last commit.
type GitChange struct {
	Path   string `json:"path"`   // absolute; a new folder ends in "/"
	Status string `json:"status"` // modified, added, untracked, deleted, renamed or conflict
	Old    string `json:"old"`    // the path before a rename
}

// GitStatus is the state of the repository a folder is in.
type GitStatus struct {
	Root    string      `json:"root"` // empty if the folder is not in a repository
	Branch  string      `json:"branch"`
	Ahead   int         `json:"ahead"`
	Behind  int         `json:"behind"`
	Changes []GitChange `json:"changes"`
	Ignored []string    `json:"ignored"` // names in the folder itself that git ignores
}

const maxChanges = 5000

// GitStatus reads git's view of the repository containing dir. It takes no
// locks, so it cannot get in the way of an agent using git at the same time.
func (a *App) GitStatus(target, dir string) (*GitStatus, error) {
	conn, err := a.live(target)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	if native(target) {
		out, err := nativeGitStatus(ctx, dir)
		if err != nil {
			return nil, err
		}
		return parseGitStatus(out), nil
	}
	out, err := conn.Script(ctx, pathSetup+`cd `+quotePath(dir)+` 2>/dev/null && command -v git >/dev/null 2>&1 || exit 0
export GIT_OPTIONAL_LOCKS=0
root=$(git rev-parse --show-toplevel 2>/dev/null) && [ -n "$root" ] || exit 0
printf '%s\0' "$root"
git -c core.fsmonitor=false status --porcelain=v1 -z -b --untracked-files=normal
printf '\001\0'
printf '%s\0' * .[!.]* | git check-ignore -z --stdin 2>/dev/null || true
`)
	if err != nil {
		return nil, err
	}
	return parseGitStatus(out), nil
}

var trackRe = regexp.MustCompile(`(ahead|behind) (\d+)`)

func parseGitStatus(out string) *GitStatus {
	s := &GitStatus{Changes: []GitChange{}, Ignored: []string{}}
	out, ignored, _ := strings.Cut(out, "\x01\x00")
	for name := range strings.SplitSeq(ignored, "\x00") {
		if name != "" && name != "*" && name != ".[!.]*" { // patterns that matched nothing
			s.Ignored = append(s.Ignored, name)
		}
	}
	f := strings.Split(out, "\x00")
	if len(f) < 2 {
		return s
	}
	s.Root = f[0]
	for i := 1; i < len(f) && len(s.Changes) < maxChanges; i++ {
		line := f[i]
		if len(line) < 4 {
			continue
		}
		code, name := line[:2], line[3:]
		if code == "##" {
			for _, m := range trackRe.FindAllStringSubmatch(name, -1) {
				n, _ := strconv.Atoi(m[2])
				if m[1] == "ahead" {
					s.Ahead = n
				} else {
					s.Behind = n
				}
			}
			name = strings.TrimPrefix(name, "No commits yet on ")
			name, _, _ = strings.Cut(name, "...")
			if s.Branch = name; strings.HasPrefix(name, "HEAD (") {
				s.Branch = "no branch"
			}
			continue
		}
		full := path.Join(s.Root, name)
		if strings.HasSuffix(name, "/") {
			full += "/"
		}
		c := GitChange{Path: full, Status: gitStatus(code)}
		if strings.ContainsAny(code, "RC") {
			if i++; i < len(f) { // the old name follows
				c.Old = path.Join(s.Root, f[i])
			}
		}
		s.Changes = append(s.Changes, c)
	}
	return s
}

func gitStatus(code string) string {
	switch {
	case code == "??":
		return "untracked"
	case strings.Contains(code, "U") || code == "AA" || code == "DD":
		return "conflict"
	case strings.ContainsAny(code, "RC"):
		return "renamed"
	case strings.Contains(code, "D"):
		return "deleted"
	case strings.Contains(code, "A"):
		return "added"
	}
	return "modified"
}

// DiffLine is a line of a comparison. Old and New are its line numbers, 0 if
// it is not on that side. Kind is " ", "-", "+", or "@" where lines were left out.
type DiffLine struct {
	Kind string `json:"kind"`
	Old  int    `json:"old"`
	New  int    `json:"new"`
	Text string `json:"text"`
}

// GitDiff compares a file with the last commit.
type GitDiff struct {
	Lines  []DiffLine `json:"lines"`
	Binary bool       `json:"binary"`
	Cut    bool       `json:"cut"` // too long to show whole
}

const (
	maxDiffBytes = 3 << 20
	maxDiffLines = 20000
	wholeFile    = 5000 // files up to this many lines are shown whole
)

// GitDiff compares a file as it is now with the last commit. old is its former
// path if it was renamed.
func (a *App) GitDiff(target, file, old string) (*GitDiff, error) {
	if !isAbs(file) || old != "" && !isAbs(old) {
		return nil, errors.New("bad path")
	}
	conn, err := a.live(target)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	if native(target) {
		out, err := nativeGitDiff(ctx, file, old)
		if err != nil {
			return nil, err
		}
		return parseDiff(out), nil
	}
	// A deleted file's folder may be gone too, so start from the nearest one left.
	out, err := conn.Script(ctx, pathSetup+`f=`+sshx.Quote(file)+` o=`+sshx.Quote(old)+`
d=${f%/*}; while [ -n "$d" ] && [ ! -d "$d" ]; do d=${d%/*}; done
cd "${d:-/}" || exit 1
export GIT_OPTIONAL_LOCKS=0 GIT_LITERAL_PATHSPECS=1
base=$(git rev-parse -q --verify HEAD) || base=$(git hash-object -t tree /dev/null) || exit 1
n=0; [ -f "$f" ] && n=$(wc -l <"$f")
u=3; [ "$n" -le `+strconv.Itoa(wholeFile)+` ] && u=1000000
g() { git -c core.quotePath=false -c core.fsmonitor=false diff --no-color --no-ext-diff --no-textconv -U$u "$@"; }
{ if [ -n "$o" ]; then r=$(git rev-parse --show-toplevel); g "$base:${o#"$r"/}" -- "$f"
elif git ls-files --error-unmatch -- "$f" >/dev/null 2>&1 || git cat-file -e "$base:./${f##*/}" 2>/dev/null; then g "$base" -- "$f"
else g --no-index -- /dev/null "$f"; fi; } | head -c `+strconv.Itoa(maxDiffBytes)+`
`)
	if err != nil {
		return nil, err
	}
	return parseDiff(out), nil
}

var hunkRe = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@(.*)`)

func parseDiff(out string) *GitDiff {
	d := &GitDiff{Lines: []DiffLine{}, Cut: len(out) >= maxDiffBytes}
	before, after, inHunk := 0, 0, false
	for line := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if m := hunkRe.FindStringSubmatch(line); m != nil {
			before, _ = strconv.Atoi(m[1])
			after, _ = strconv.Atoi(m[2])
			if before > 1 || after > 1 {
				d.Lines = append(d.Lines, DiffLine{Kind: "@", Text: strings.TrimSpace(m[3])})
			}
			inHunk = true
			continue
		}
		if !inHunk {
			d.Binary = d.Binary || strings.HasPrefix(line, "Binary files ")
			continue
		}
		if line == "" || line[0] == '\\' { // "\ No newline at end of file"
			continue
		}
		if len(d.Lines) == maxDiffLines {
			d.Cut = true
			break
		}
		l := DiffLine{Kind: line[:1], Text: strings.TrimSuffix(line[1:], "\r")}
		switch l.Kind {
		case " ":
			l.Old, l.New = before, after
			before++
			after++
		case "-":
			l.Old = before
			before++
		case "+":
			l.New = after
			after++
		default:
			inHunk = false
			continue
		}
		d.Lines = append(d.Lines, l)
	}
	return d
}
