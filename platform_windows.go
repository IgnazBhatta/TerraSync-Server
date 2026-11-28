//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ---------------------------------------------------------------- desktop

func openBrowser(url string) {
	cmd := exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	cmd.SysProcAttr = hiddenSysProcAttr()
	_ = cmd.Start()
}

func openInFileManager(path string, selectIt bool) error {
	if selectIt {
		return exec.Command("explorer.exe", "/select,"+path).Start()
	}
	return exec.Command("explorer.exe", path).Start()
}

func showErrorFile(path string) {
	cmd := exec.Command("notepad.exe", path)
	cmd.SysProcAttr = hiddenSysProcAttr()
	_ = cmd.Start()
}

func pickPath(kind, title string) (string, error) {
	if title == "" {
		title = "Select"
	}
	safe := strings.ReplaceAll(title, "'", "''")
	var script string
	if kind == "folder" {
		script = fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = '%s'
$d.ShowNewFolderButton = $true
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $d.SelectedPath }`, safe)
	} else {
		script = fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = '%s'
$d.Filter = 'TerrariaServer.exe|TerrariaServer.exe|Programs (*.exe)|*.exe|All files (*.*)|*.*'
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { Write-Output $d.FileName }`, safe)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-WindowStyle", "Hidden", "-Command", script)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("the file picker could not be opened: %w", err)
	}
	p := strings.TrimSpace(string(out))
	if p == "" {
		return "", errors.New("nothing was selected")
	}
	return p, nil
}

// ---------------------------------------------------------------- detection

func detectServerExe() string {
	home, _ := os.UserHomeDir()
	var candidates []string
	candidates = append(candidates,
		filepath.Join(home, "Games", "Terraria-SteamRIP.com", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, "Documents", "My Games", "Terraria", "TerrariaServer.exe"),
		`C:\Program Files (x86)\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
		`C:\Program Files\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
	)
	for _, g := range []string{
		filepath.Join(home, "Games", "*", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, "Games", "*", "TerrariaServer.exe"),
		filepath.Join(home, "Desktop", "*", "Terraria", "TerrariaServer.exe"),
	} {
		if m, _ := filepath.Glob(g); len(m) > 0 {
			candidates = append(candidates, m...)
		}
	}
	for _, d := range []string{"C", "D", "E", "F", "G"} {
		candidates = append(candidates,
			d+`:SteamLibrary\steamapps\common\Terraria\TerrariaServer.exe`,
			d+`:\SteamLibrary\steamapps\common\Terraria\TerrariaServer.exe`,
			d+`:\Program Files (x86)\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func detectRclone(exeDir string) string {
	if p := filepath.Join(exeDir, "rclone.exe"); fileExists(p) {
		return p
	}
	if p, err := exec.LookPath("rclone.exe"); err == nil {
		return p
	}
	if p, err := exec.LookPath("rclone"); err == nil {
		return p
	}
	for _, d := range []string{"C", "D", "E"} {
		p := d + `:\rclone\rclone.exe`
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func detectWorldDir() string {
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, "Documents", "My Games", "Terraria", "Worlds")
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	return p
}

// ---------------------------------------------------------------- rclone setup

func rcloneSetupScript(dataDir, rcloneExe string) (string, []byte) {
	script := filepath.Join(dataDir, "rclone-setup.cmd")
	content := "@echo off\r\n" +
		"title TerrariaSync - Google Drive setup\r\n" +
		"echo This window connects TerrariaSync to your Google Drive.\r\n" +
		"echo Follow the steps in the TerrariaSync page (Help: How to connect Google Drive).\r\n" +
		"echo.\r\n" +
		"\"" + rcloneExe + "\" config\r\n" +
		"echo.\r\n" +
		"echo Finished. Close this window and press \"Test connection\" in TerrariaSync.\r\n" +
		"pause\r\n"
	return script, []byte(content)
}

func startRcloneSetup(script string) (*exec.Cmd, error) {
	return startScriptCmd(script), nil
}
