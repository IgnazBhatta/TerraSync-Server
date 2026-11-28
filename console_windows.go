//go:build windows

package main

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/UserExistsError/conpty"
)

// consoleNewline is what a Terraria console expects at the end of a command.
const consoleNewline = "\r"

func startConsole(cfg *Config, generatedCfg string, logf func(string, ...any)) (consoleProc, error) {
	if !conpty.IsConPtyAvailable() {
		return nil, errors.New("this Windows version does not support pseudo-consoles (needs Windows 10 1809 or newer)")
	}

	cmdline := quoteArg(cfg.ServerExe) + " -config " + quoteArg(generatedCfg)
	for _, a := range cfg.ExtraArgs {
		if strings.TrimSpace(a) != "" {
			cmdline += " " + a
		}
	}
	logf("Launching: %s", cmdline)

	p, err := conpty.Start(cmdline,
		conpty.ConPtyDimensions(200, 40),
		conpty.ConPtyWorkDir(filepath.Dir(cfg.ServerExe)))
	if err != nil {
		return nil, fmt.Errorf("could not start TerrariaServer: %w", err)
	}
	return p, nil
}

func killTree(pid int) {
	if pid <= 0 {
		return
	}
	cmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	cmd.SysProcAttr = hiddenSysProcAttr()
	_ = cmd.Run()
}

func quoteArg(s string) string {
	if strings.ContainsAny(s, " \t") || s == "" {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}
