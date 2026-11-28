//go:build !windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ---------------------------------------------------------------- desktop

func openBrowser(url string) {
	_ = exec.Command("xdg-open", url).Start()
}

func openInFileManager(path string, selectIt bool) error {
	// xdg-open cannot select a file; opening its folder is close enough.
	if selectIt {
		path = filepath.Dir(path)
	}
	return exec.Command("xdg-open", path).Start()
}

func showErrorFile(path string) {
	_ = exec.Command("xdg-open", path).Start()
}

func pickPath(kind, title string) (string, error) {
	if title == "" {
		title = "Select"
	}
	if _, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--title=" + title}
		if kind == "folder" {
			args = append(args, "--directory")
		}
		out, err := exec.Command("zenity", args...).Output()
		if err != nil {
			return "", errors.New("nothing was selected")
		}
		if p := strings.TrimSpace(string(out)); p != "" {
			return p, nil
		}
		return "", errors.New("nothing was selected")
	}
	if _, err := exec.LookPath("kdialog"); err == nil {
		var args []string
		if kind == "folder" {
			args = []string{"--getexistingdirectory", "."}
		} else {
			args = []string{"--getopenfilename", "."}
		}
		out, err := exec.Command("kdialog", args...).Output()
		if err != nil {
			return "", errors.New("nothing was selected")
		}
		if p := strings.TrimSpace(string(out)); p != "" {
			return p, nil
		}
		return "", errors.New("nothing was selected")
	}
	return "", errors.New("no graphical file picker found — install zenity or kdialog, or type the path")
}

// ---------------------------------------------------------------- detection

func detectServerExe() string {
	home, _ := os.UserHomeDir()
	cands := []string{
		filepath.Join(home, ".steam", "steam", "steamapps", "common", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, ".local", "share", "Steam", "steamapps", "common", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, ".steam", "root", "steamapps", "common", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, "Games", "Terraria", "TerrariaServer.exe"),
		"/usr/share/terraria/TerrariaServer.exe",
	}
	for _, g := range []string{
		filepath.Join(home, "*", "steamapps", "common", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, ".steam", "steam", "steamapps", "common", "*", "TerrariaServer.exe"),
	} {
		if m, _ := filepath.Glob(g); len(m) > 0 {
			cands = append(cands, m...)
		}
	}
	if p, err := exec.LookPath("TerrariaServer"); err == nil {
		cands = append(cands, p)
	}
	if p, err := exec.LookPath("TerrariaServer.exe"); err == nil {
		cands = append(cands, p)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func detectRclone(exeDir string) string {
	for _, p := range []string{
		filepath.Join(exeDir, "rclone"),
		"/usr/bin/rclone",
		"/usr/local/bin/rclone",
	} {
		if fileExists(p) {
			return p
		}
	}
	if p, err := exec.LookPath("rclone"); err == nil {
		return p
	}
	return ""
}

func detectWorldDir() string {
	home, _ := os.UserHomeDir()
	var cands []string
	// Steam runs Terraria through Proton, so the world lives inside the prefix.
	for _, base := range []string{
		filepath.Join(home, ".steam", "steam", "steamapps"),
		filepath.Join(home, ".local", "share", "Steam", "steamapps"),
		filepath.Join(home, ".steam", "root", "steamapps"),
	} {
		cands = append(cands, filepath.Join(base, "compatdata", "105600", "pfx", "drive_c", "users", "steamuser", "Documents", "My Games", "Terraria", "Worlds"))
	}
	// Native / TShock installs.
	cands = append(cands,
		filepath.Join(home, ".local", "share", "Terraria", "Worlds"),
		filepath.Join(home, ".config", "Terraria", "Worlds"),
		filepath.Join(home, "Games", "Terraria", "Worlds"),
	)
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	// The Proton user folder is not always "steamuser".
	for _, base := range []string{
		filepath.Join(home, ".steam", "steam", "steamapps"),
		filepath.Join(home, ".local", "share", "Steam", "steamapps"),
	} {
		if m, _ := filepath.Glob(filepath.Join(base, "compatdata", "105600", "pfx", "drive_c", "users", "*", "Documents", "My Games", "Terraria", "Worlds")); len(m) > 0 {
			return m[0]
		}
	}
	return cands[len(cands)-3]
}

// ---------------------------------------------------------------- rclone setup

func rcloneSetupScript(dataDir, rcloneExe string) (string, []byte) {
	script := filepath.Join(dataDir, "rclone-setup.sh")
	content := "#!/bin/sh\n" +
		"echo \"This window connects TerrariaSync to your Google Drive.\"\n" +
		"echo \"Follow the steps in the TerrariaSync page (Help: How to connect Google Drive).\"\n" +
		"echo\n" +
		"\"" + rcloneExe + "\" config\n" +
		"echo\n" +
		"printf 'Finished. Close this window and press \"Test connection\" in TerrariaSync.\\nPress Enter...'\n" +
		"read _\n"
	return script, []byte(content)
}

func startRcloneSetup(script string) (*exec.Cmd, error) {
	terminals := [][]string{
		{"x-terminal-emulator", "-e", "sh", script},
		{"gnome-terminal", "--", "sh", script},
		{"konsole", "-e", "sh", script},
		{"alacritty", "-e", "sh", script},
		{"kitty", "sh", script},
		{"xterm", "-e", "sh", script},
	}
	for _, t := range terminals {
		if _, err := exec.LookPath(t[0]); err == nil {
			return exec.Command(t[0], t[1:]...), nil
		}
	}
	return nil, fmt.Errorf("no terminal emulator found — run \"%s config\" yourself, then press Test connection", "rclone")
}
