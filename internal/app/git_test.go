package app

import (
	"fmt"
	"reflect"
	"testing"
)

func TestParseGitStatus(t *testing.T) {
	got := parseGitStatus("/srv/app\x00## main...origin/main [ahead 2, behind 1]\x00 M a b.go\x00R  new.go\x00old.go\x00?? docs/\x00UU x\x00 D gone\x00AM fresh\x00\x01\x00dist\x00.env\x00")
	want := &GitStatus{Root: "/srv/app", Branch: "main", Ahead: 2, Behind: 1, Changes: []GitChange{
		{Path: "/srv/app/a b.go", Status: "modified"}, {Path: "/srv/app/new.go", Status: "renamed", Old: "/srv/app/old.go"}, {Path: "/srv/app/docs/", Status: "untracked"},
		{Path: "/srv/app/x", Status: "conflict"}, {Path: "/srv/app/gone", Status: "deleted"}, {Path: "/srv/app/fresh", Status: "added"}}, Ignored: []string{"dist", ".env"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
	for in, branch := range map[string]string{"/r\x00## No commits yet on dev\x00": "dev", "/r\x00## HEAD (no branch)\x00": "no branch", "/r\x00## fix/a.b\x00": "fix/a.b", "": ""} {
		if g := parseGitStatus(in); g.Branch != branch || len(g.Changes) != 0 {
			t.Errorf("%q: %+v", in, g)
		}
	}
}

func TestGitStatusOnHost(t *testing.T) {
	r := newRig(t)
	ok(t, r.Connect("box"))
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", `mkdir -p ~/repo/src ~/plain && cd ~/repo && git init -q -b main && git config user.email t@example.test && git config user.name t && echo 1 > src/a.go && echo 1 > "it's é.md" && echo 1 > gone && git add . && git commit -qm one && echo 2 > src/a.go && echo 2 > "it's é.md" && rm gone && mkdir new && touch new/f && ln -s ~/repo/src ~/link`)
	want := []GitChange{{Path: "/home/dev/repo/gone", Status: "deleted"}, {Path: "/home/dev/repo/it's é.md", Status: "modified"}, {Path: "/home/dev/repo/src/a.go", Status: "modified"}, {Path: "/home/dev/repo/new/", Status: "untracked"}}
	for _, dir := range []string{"~/repo", "~/repo/src", "~/link"} {
		g := must[*GitStatus](t)(r.GitStatus("box", dir))
		if g.Root != "/home/dev/repo" || g.Branch != "main" || !reflect.DeepEqual(g.Changes, want) {
			t.Errorf("%s: %+v", dir, g)
		}
	}
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", `cd ~/repo && printf 'out/\n*.log\n' > .git/info/exclude && mkdir -p out/deep && touch out/x "a b.log" .hid.log`)
	for dir, want := range map[string][]string{"~/repo": {"a b.log", "out", ".hid.log"}, "~/repo/out": {"deep", "x"}, "~/repo/src": {}} {
		if g := must[*GitStatus](t)(r.GitStatus("box", dir)); !reflect.DeepEqual(g.Ignored, want) {
			t.Errorf("ignored in %s: %q", dir, g.Ignored)
		}
	}
	if g := must[*GitStatus](t)(r.GitStatus("box", "~/plain")); g.Root != "" || len(g.Changes) != 0 {
		t.Errorf("outside a repository: %+v", g)
	}

	text := func(file, old string) (out []string) {
		for _, l := range must[*GitDiff](t)(r.GitDiff("box", "/home/dev/repo/"+file, old)).Lines {
			out = append(out, fmt.Sprintf("%s%d,%d %s", l.Kind, l.Old, l.New, l.Text))
		}
		return
	}
	sh(t, "docker", "exec", "-u", "dev", r.container, "sh", "-c", `cd ~/repo && git mv src/a.go src/b.go && printf '1\n- x\n' > src/b.go && printf 'n1\nn2' > new/f && mkdir deep && echo q > deep/q && git add deep && git commit -qm two -- deep && rm -r deep && head -c 100 /dev/zero > new/bin`)
	for _, c := range []struct {
		file, old string
		want      []string
	}{
		{"it's é.md", "", []string{"-1,0 1", "+0,1 2"}},
		{"gone", "", []string{"-1,0 1"}},
		{"deep/q", "", []string{"-1,0 q"}},
		{"new/f", "", []string{"+0,1 n1", "+0,2 n2"}},
		{"src/b.go", "/home/dev/repo/src/a.go", []string{" 1,1 1", "+0,2 - x"}},
	} {
		if got := text(c.file, c.old); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q", c.file, got)
		}
	}
	if d := must[*GitDiff](t)(r.GitDiff("box", "/home/dev/repo/new/bin", "")); !d.Binary {
		t.Errorf("%+v", d)
	}
}

func TestParseDiffGaps(t *testing.T) {
	d := parseDiff("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -10,2 +10,3 @@ func f\n a\n+b\r\n c\n\\ No newline at end of file\n")
	want := []DiffLine{{"@", 0, 0, "func f"}, {" ", 10, 10, "a"}, {"+", 0, 11, "b"}, {" ", 11, 12, "c"}}
	if !reflect.DeepEqual(d.Lines, want) {
		t.Errorf("%+v", d)
	}
}
