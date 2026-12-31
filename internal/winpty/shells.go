package winpty

import (
	"os"
	"os/exec"
	"path/filepath"
)

// Shell is a shell that a session on Windows can run.
type Shell struct {
	ID   string `json:"value"`
	Name string `json:"label"`
}

// Shells lists the shells of this computer, the usual one first.
func Shells() []Shell {
	all := []Shell{{"powershell", "PowerShell"}, {"cmd", "Command Prompt"}}
	if gitBash() != "" {
		all = append(all, Shell{"bash", "Git Bash"})
	}
	return all
}

// gitBash finds the bash of Git for Windows. The bash.exe that is usually on
// the PATH is another one, which starts Linux.
func gitBash() string {
	var roots []string
	if git, err := exec.LookPath("git.exe"); err == nil {
		dir := filepath.Dir(git) // cmd, bin or mingw64\bin
		roots = append(roots, filepath.Dir(dir), filepath.Dir(filepath.Dir(dir)))
	}
	for _, v := range []string{"ProgramW6432", "ProgramFiles"} {
		if dir := os.Getenv(v); dir != "" {
			roots = append(roots, filepath.Join(dir, "Git"))
		}
	}
	if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
		roots = append(roots, filepath.Join(dir, "Programs", "Git"))
	}
	for _, r := range roots {
		bash := filepath.Join(r, "bin", "bash.exe")
		if _, err := os.Stat(filepath.Join(r, "usr", "bin", "bash.exe")); err != nil {
			continue
		}
		if _, err := os.Stat(bash); err == nil {
			return bash
		}
	}
	return ""
}
