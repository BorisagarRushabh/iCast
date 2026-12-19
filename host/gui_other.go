//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
)

func hideConsole(cmd *exec.Cmd) {}
func showError(msg string)      { fmt.Fprintln(os.Stderr, msg) }
func cmdInstall() int {
	fmt.Fprintln(os.Stderr, "shortcuts are only created on Windows")
	return 1
}
