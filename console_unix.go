//go:build !windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/creack/pty"
)

// consoleNewline is what a Terraria console expects at the end of a command.
const consoleNewline = "\n"

// unixConsole adapts a pty plus its child process to consoleProc.
type unixConsole struct {
	f   *os.File
	cmd *exec.Cmd
}

func (p *unixConsole) Read(b []byte) (int, error)  { return p.f.Read(b) }
func (p *unixConsole) Write(b []byte) (int, error) { return p.f.Write(b) }
func (p *unixConsole) Close() error                { return p.f.Close() }
func (p *unixConsole) Pid() int                    { return p.cmd.Process.Pid }

func (p *unixConsole) Wait(_ context.Context) (uint32, error) {
	err := p.cmd.Wait()
	code := uint32(0)
	if p.cmd.ProcessState != nil {
		code = uint32(p.cmd.ProcessState.ExitCode())
	}
	return code, err
}

func startConsole(cfg *Config, generatedCfg string, logf func(string, ...any)) (consoleProc, error) {
	exe, args, err := serverCommand(cfg, generatedCfg)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(cfg.ServerExe)

	shown := append([]string{exe}, args...)
	logf("Launching: %s", strings.Join(shown, " "))

	f, err := pty.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("could not start the server: %w", err)
	}
	return &unixConsole{f: f, cmd: cmd}, nil
}

// serverCommand builds the command line. A Windows TerrariaServer.exe is run
// through Wine; a native Linux server binary is run directly.
func serverCommand(cfg *Config, generatedCfg string) (string, []string, error) {
	args := []string{"-config", cfg.serverPath(generatedCfg)}
	for _, a := range cfg.ExtraArgs {
		if strings.TrimSpace(a) != "" {
			args = append(args, a)
		}
	}
	if strings.EqualFold(filepath.Ext(cfg.ServerExe), ".exe") {
		wine, err := exec.LookPath("wine")
		if err != nil {
			return "", nil, errors.New("TerrariaServer.exe needs Wine on Linux — install wine (e.g. pacman -S wine) or choose a native server binary in Settings")
		}
		return wine, append([]string{cfg.serverPath(cfg.ServerExe)}, args...), nil
	}
	return cfg.ServerExe, args, nil
}

// killTree kills the whole process group: pty.Start puts the child in its own
// session, so the group id equals its pid.
func killTree(pid int) {
	if pid <= 0 {
		return
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
