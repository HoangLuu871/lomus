package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestNativePath(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\me`: "C:/Users/me", "/C:/Users": "C:/Users", "C:": "C:/", "c:/": "c:/", "/": "/", "~": "~", `~\a b`: "~/a b", `\\srv\share`: "//srv/share",
	} {
		if got := nativePath(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// The Go versions of the scripts work the same everywhere, so they are tested everywhere.
func TestNativeFindAndGit(t *testing.T) {
	dir := filepath.ToSlash(must[string](t)(filepath.EvalSymlinks(t.TempDir())))
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	write := func(name, text string) {
		t.Helper()
		ok(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		ok(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
	}
	run := func(args ...string) {
		t.Helper()
		if out, err := git(ctx, dir, "", maxGitOutput, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "core.autocrlf=false"}, args...)...); err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
	}
	status := func(sub string) *GitStatus {
		t.Helper()
		return parseGitStatus(must[string](t)(nativeGitStatus(ctx, dir+sub)))
	}
	if s := status(""); s.Root != "" {
		t.Errorf("a repository out of nowhere: %+v", s)
	}
	run("init", "-q", "-b", "main")
	write("new.txt", "1\n2\n")
	if d := parseDiff(must[string](t)(nativeGitDiff(ctx, dir+"/new.txt", ""))); len(d.Lines) != 2 || d.Lines[0].Kind != "+" {
		t.Errorf("before the first commit: %+v", d)
	}
	write("my src/é[1].txt", "one\ntwo\n")
	write("moved.txt", "a\nb\nc\nd\ne\n")
	write("gone/x.txt", "bye\n")
	write(".gitignore", "*.log\n")
	run("add", ".")
	run("commit", "-qm", "first")
	write("my src/é[1].txt", "one\n2\n")
	write("noise.log", "")
	write("node_modules/two.txt", "")
	run("mv", "moved.txt", "there.txt")
	ok(t, os.RemoveAll(filepath.Join(dir, "gone")))

	s := status("")
	if s.Root != dir || s.Branch != "main" || !slices.Equal(s.Ignored, []string{"noise.log"}) {
		t.Errorf("%+v", s)
	}
	for _, want := range []GitChange{{dir + "/my src/é[1].txt", "modified", ""}, {dir + "/there.txt", "renamed", dir + "/moved.txt"},
		{dir + "/gone/x.txt", "deleted", ""}, {dir + "/node_modules/", "untracked", ""}} {
		if !slices.Contains(s.Changes, want) {
			t.Errorf("%+v is not in %+v", want, s.Changes)
		}
	}
	if s := status("/my src"); s.Root != dir {
		t.Errorf("in a subfolder: %+v", s)
	}
	kinds := func(file, old string) (k string) {
		t.Helper()
		for _, l := range parseDiff(must[string](t)(nativeGitDiff(ctx, dir+file, old))).Lines {
			k += l.Kind
		}
		return k
	}
	if k := kinds("/my src/é[1].txt", ""); k != " -+" {
		t.Errorf("modified: %q", k)
	}
	if k := kinds("/gone/x.txt", ""); k != "-" {
		t.Errorf("deleted: %q", k)
	}
	if k := kinds("/there.txt", dir+"/moved.txt"); k != "" {
		t.Errorf("renamed: %q", k)
	}

	hits := must[[]FileEntry](t)(nativeFind(ctx, dir, `*\[1*`))
	if len(hits) != 1 || hits[0] != (FileEntry{Name: "my src/é[1].txt", Path: dir + "/my src/é[1].txt"}) {
		t.Errorf("%+v", hits)
	}
	if hits := must[[]FileEntry](t)(nativeFind(ctx, dir, "*two*")); len(hits) != 0 {
		t.Errorf("looked in node_modules: %+v", hits)
	}
}
