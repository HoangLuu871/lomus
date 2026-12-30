package hostlink

import "os/exec"

func ownGroup(*exec.Cmd) {} // the helper never runs on Windows
