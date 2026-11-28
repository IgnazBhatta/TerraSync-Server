//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

func hiddenSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true}
}

// startScriptCmd opens a .cmd file in its own console window, the same way
// double-clicking it would. `start` creates a real console for the child, so
// the program inside can read the keyboard (Go would otherwise hand it NUL and
// it would exit immediately).
//
// The command line is set verbatim: building it from separate arguments lets
// Go's escaping mangle paths that contain spaces.
func startScriptCmd(script string) *exec.Cmd {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine:    `/c start "TerrariaSync - Google Drive setup" "` + script + `"`,
		HideWindow: true,
	}
	return cmd
}
