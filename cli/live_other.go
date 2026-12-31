//go:build !windows

package main

import (
	"os"
	"os/exec"
)

func liveBrowser() string                { return os.Getenv("MARGIN_BROWSER") }
func liveTie(cmd *exec.Cmd) (end func()) { return func() { cmd.Process.Kill() } }
