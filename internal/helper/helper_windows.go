package helper

import "embed"

//go:embed all:distwin
var forWindows embed.FS

func init() { windowsDist = forWindows }
