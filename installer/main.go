//go:build windows

// TerrariaSync setup: a single self-contained installer for the second PC.
//
// It embeds TerrariaSync.exe, rclone.exe, rclone.conf (the Google Drive login)
// and the player README, then:
//
//  1. copies the app + rclone to %LOCALAPPDATA%\TerrariaSync\app
//  2. installs the rclone config to %APPDATA%\rclone\rclone.conf
//  3. finds TerrariaServer.exe (asking if it can't)
//  4. writes a ready-to-use config.json
//  5. makes a desktop shortcut and starts the app
//
// Build it with scripts\build-installer.ps1.
package main

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

//go:embed assets
var assets embed.FS

const (
	remoteName = "gdrive"
	remotePath = "gdrive:TerrariaSync"
)

// zerotierNetwork is filled in by scripts\build-installer.ps1 from this PC's
// ZeroTier configuration, e.g. -X main.zerotierNetwork=52b337794f8accbc
var zerotierNetwork = ""

type Config struct {
	Nickname      string   `json:"nickname"`
	ServerExe     string   `json:"serverExe"`
	WorldDir      string   `json:"worldDir"`
	WorldName     string   `json:"worldName"`
	Port          int      `json:"port"`
	MaxPlayers    int      `json:"maxPlayers"`
	Password      string   `json:"password"`
	Motd          string   `json:"motd"`
	AutosaveMin   int      `json:"autosaveMin"`
	ExtraArgs     []string `json:"extraArgs"`
	CloudBackend  string   `json:"cloudBackend"`
	RcloneExe     string   `json:"rcloneExe"`
	RcloneRemote  string   `json:"rcloneRemote"`
	LocalCloudDir string   `json:"localCloudDir"`
	BackupEvery   int      `json:"backupEvery"`
	ListenAddr    string   `json:"listenAddr"`
	OpenBrowser   bool     `json:"openBrowser"`
}

func main() {
	r := bufio.NewReader(os.Stdin)

	fmt.Println("==========================================================")
	fmt.Println("  TerrariaSync setup")
	fmt.Println("  one shared Terraria world for two PCs")
	fmt.Println("==========================================================")
	fmt.Println()

	// Test mode: install into a throwaway folder, don't touch the desktop.
	testRoot := os.Getenv("TERRASYNC_SETUP_TEST_ROOT")
	interactive := testRoot == ""

	var appRoot, rcloneConf string
	if interactive {
		appRoot = filepath.Join(os.Getenv("LOCALAPPDATA"), "TerrariaSync")
		rcloneConf = filepath.Join(os.Getenv("APPDATA"), "rclone", "rclone.conf")
	} else {
		appRoot = filepath.Join(testRoot, "TerrariaSync")
		rcloneConf = filepath.Join(testRoot, "rclone", "rclone.conf")
	}
	target := filepath.Join(appRoot, "app")

	if portBusy("127.0.0.1:8720") {
		fmt.Println("TerrariaSync is already running.")
		fmt.Println("Close it first (press the power button in the page), then run setup again.")
		pause(r, interactive)
		return
	}

	if err := os.MkdirAll(target, 0o755); err != nil {
		fail(r, interactive, err)
		return
	}

	fmt.Println("1/6  Copying TerrariaSync...")
	if err := extract("assets/TerrariaSync.exe", filepath.Join(target, "TerrariaSync.exe")); err != nil {
		fail(r, interactive, err)
		return
	}
	fmt.Println("2/6  Copying rclone (the Google Drive helper)...")
	if err := extract("assets/rclone.exe", filepath.Join(target, "rclone.exe")); err != nil {
		fail(r, interactive, err)
		return
	}
	if b, err := assets.ReadFile("assets/README.txt"); err == nil && len(b) > 0 {
		_ = os.WriteFile(filepath.Join(target, "README.txt"), b, 0o644)
	}
	if err := writeLauncher(target); err != nil {
		fail(r, interactive, err)
		return
	}

	fmt.Println("3/6  Installing the Google Drive sign-in...")
	confOK, err := installRcloneConf(rcloneConf)
	if err != nil {
		fail(r, interactive, err)
		return
	}
	if !confOK && interactive {
		if err := runRcloneConfig(filepath.Join(target, "rclone.exe")); err != nil {
			fmt.Println("     ! the sign-in did not finish: " + err.Error())
		} else if !hasRemote(filepath.Join(target, "rclone.exe"), rcloneConf, remoteName) {
			fmt.Println("     ! no remote named \"" + remoteName + "\" was created.")
			fmt.Println("       Run setup again, or open Settings -> Set up Google Drive.")
		}
	}

	fmt.Println("4/6  Looking for Terraria...")
	serverExe := detectServer()
	if serverExe != "" {
		fmt.Println("     found: " + serverExe)
	} else if interactive {
		serverExe = askServerPath(r)
	}
	if serverExe == "" {
		fmt.Println("     ! TerrariaServer.exe was not found.")
		fmt.Println("       TerrariaSync is installed, but you must point it at the file in Settings.")
	}

	fmt.Println("5/6  Writing settings...")
	worldDir := filepath.Join(documentsDir(), "My Games", "Terraria", "Worlds")
	if err := os.MkdirAll(worldDir, 0o755); err != nil {
		fmt.Println("     ! could not create the world folder: " + err.Error())
	}
	cfgPath := filepath.Join(appRoot, "config.json")
	if err := writeConfig(cfgPath, serverExe, worldDir, target); err != nil {
		fail(r, interactive, err)
		return
	}

	if interactive {
		fmt.Println("6/6  Creating the desktop shortcut...")
		if err := makeShortcut(target); err != nil {
			fmt.Println("     ! could not create the shortcut: " + err.Error())
			fmt.Println("       Use this instead: " + filepath.Join(target, "Start TerrariaSync.vbs"))
		}
	} else {
		fmt.Println("6/6  (test mode: skipping desktop shortcut)")
	}

	fmt.Println()
	checkCloud(filepath.Join(target, "rclone.exe"), rcloneConf)

	fmt.Println()
	setupZeroTier(r, interactive)

	fmt.Println()
	fmt.Println("----------------------------------------------------------")
	fmt.Println("  Installed to:")
	fmt.Println("    " + target)
	fmt.Println("  Settings:")
	fmt.Println("    " + cfgPath)
	fmt.Println("----------------------------------------------------------")
	fmt.Println()

	if interactive {
		fmt.Println("Starting TerrariaSync... your browser will open.")
		fmt.Println("On the Play tab press \"Start server\".")
		fmt.Println()
		launch(target)
	}
	pause(r, interactive)
}

// ------------------------------------------------------------------ steps

func installRcloneConf(dst string) (bool, error) {
	b, err := assets.ReadFile("assets/rclone.conf")
	if err != nil {
		b = nil
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return false, err
	}
	if old, err := os.ReadFile(dst); err == nil && !bytes.Equal(old, b) {
		backup := dst + ".backup-" + time.Now().Format("20060102-150405")
		_ = os.WriteFile(backup, old, 0o600)
		fmt.Println("     (kept the old sign-in as " + filepath.Base(backup) + ")")
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		return false, err
	}
	fmt.Println("     Google Drive sign-in installed.")
	return true, nil
}

// runRcloneConfig signs this PC in to Google Drive. It runs in the setup
// window, which is a real console, so rclone can ask its questions.
func runRcloneConfig(rcloneExe string) error {
	fmt.Println("     This setup file has no sign-in, so we'll create one now.")
	fmt.Println("     Answers: n, gdrive, drive, Enter, Enter, 1, Enter, n, y, then log in,")
	fmt.Println("     then n and y, then q.")
	fmt.Println()
	cmd := exec.Command(rcloneExe, "config")
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func hasRemote(rcloneExe, conf, name string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, rcloneExe, "listremotes", "--config", conf).CombinedOutput()
	return err == nil && strings.Contains(string(out), name+":")
}

func writeConfig(path, serverExe, worldDir, target string) error {
	var c Config
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}), &c)
	}
	if c.Nickname == "" {
		c.Nickname = strings.ToLower(hostname())
	}
	if c.ServerExe == "" {
		c.ServerExe = serverExe
	}
	if c.WorldDir == "" {
		c.WorldDir = worldDir
	}
	if c.WorldName == "" {
		c.WorldName = "Hard"
	}
	if c.Port == 0 {
		c.Port = 7777
	}
	if c.MaxPlayers == 0 {
		c.MaxPlayers = 8
	}
	if c.AutosaveMin == 0 {
		c.AutosaveMin = 3
	}
	if c.Motd == "" {
		c.Motd = "Hard - Journey world"
	}
	if c.CloudBackend == "" {
		c.CloudBackend = "rclone"
	}
	// rclone always lives next to the app after an install.
	c.RcloneExe = filepath.Join(target, "rclone.exe")
	if c.RcloneRemote == "" {
		c.RcloneRemote = remotePath
	}
	if c.BackupEvery == 0 {
		c.BackupEvery = 5
	}
	if c.ListenAddr == "" {
		c.ListenAddr = "127.0.0.1:8720"
	}
	c.OpenBrowser = true
	if c.ExtraArgs == nil {
		c.ExtraArgs = []string{}
	}

	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeLauncher(target string) error {
	content := "Set sh = CreateObject(\"WScript.Shell\")\r\n" +
		"Set fso = CreateObject(\"Scripting.FileSystemObject\")\r\n" +
		"dir = fso.GetParentFolderName(WScript.ScriptFullName)\r\n" +
		"sh.CurrentDirectory = dir\r\n" +
		"sh.Run \"\"\"\" & dir & \"\\TerrariaSync.exe\"\"\", 0, False\r\n"
	return os.WriteFile(filepath.Join(target, "Start TerrariaSync.vbs"), []byte(content), 0o644)
}

func makeShortcut(target string) error {
	vbs := filepath.Join(target, "Start TerrariaSync.vbs")
	exe := filepath.Join(target, "TerrariaSync.exe")
	script := fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$desktop = [Environment]::GetFolderPath('Desktop')
$ws = New-Object -ComObject WScript.Shell
$sc = $ws.CreateShortcut((Join-Path $desktop 'Terraria.lnk'))
$sc.TargetPath = 'wscript.exe'
$sc.Arguments = '"%s"'
$sc.WorkingDirectory = '%s'
$sc.IconLocation = '%s,0'
$sc.Description = 'TerrariaSync - our shared Terraria world'
$sc.Save()
Write-Output 'ok'`, psq(vbs), psq(target), psq(exe))
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func checkCloud(rcloneExe, conf string) {
	fmt.Println("Checking the Google Drive connection...")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	remotes, err := exec.CommandContext(ctx, rcloneExe, "listremotes", "--config", conf).CombinedOutput()
	if err != nil || !strings.Contains(string(remotes), remoteName+":") {
		fmt.Println("     ! the Google Drive account is not set up yet.")
		fmt.Println("       Open Settings -> Set up Google Drive (rclone) once.")
		return
	}

	out, err := exec.CommandContext(ctx, rcloneExe, "lsf", remoteName+":", "--max-depth", "1", "--config", conf).CombinedOutput()
	if err != nil {
		fmt.Println("     ! could not reach Google Drive: " + lastLine(string(out)))
		fmt.Println("       Check the internet connection, then press \"Test connection\" in Settings.")
		return
	}
	fmt.Println("     Google Drive is connected.")
	if strings.Contains(string(out), "TerrariaSync/") {
		fmt.Println("     The shared world folder was found.")
	} else {
		fmt.Println("     (the shared world folder is empty - the first player to press Start uploads it)")
	}
}

// ------------------------------------------------------------------ zerotier

const ztDir = `C:\Program Files (x86)\ZeroTier\One`

// ztCliDir returns the folder holding zerotier-cli.bat, or "".
func ztCliDir() string {
	for _, d := range []string{ztDir, `C:\Program Files\ZeroTier\One`} {
		p := filepath.Join(d, "zerotier-cli.bat")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return d
		}
	}
	return ""
}

func ztInstalled() bool {
	if ztCliDir() != "" {
		return true
	}
	_, err := os.Stat(`C:\ProgramData\ZeroTier\One\zerotier-one_x64.exe`)
	return err == nil
}

func ztJoined(network string) bool {
	if network == "" {
		return false
	}
	base := filepath.Join(`C:\ProgramData\ZeroTier\One\networks.d`, network)
	for _, p := range []string{base + ".conf", base + ".local.conf"} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func ztNodeID() string {
	b, err := os.ReadFile(`C:\ProgramData\ZeroTier\One\identity.public`)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(b))
	if len(s) >= 10 {
		return s[:10]
	}
	return ""
}

func setupZeroTier(r *bufio.Reader, interactive bool) {
	fmt.Println("ZeroTier (the private network the two PCs meet on):")
	if zerotierNetwork == "" {
		fmt.Println("     ! no ZeroTier network was baked into this setup file.")
		fmt.Println("       Install ZeroTier on both PCs and join the same network.")
		return
	}

	installed := ztInstalled()
	if !interactive {
		fmt.Printf("     (test mode) installed=%v joined=%v network=%s node=%s\n",
			installed, ztJoined(zerotierNetwork), zerotierNetwork, ztNodeID())
		return
	}

	if !installed {
		fmt.Println("     ZeroTier is not installed.")
		if !askYes(r, "     Install it now? (Windows will ask for permission)") {
			fmt.Println("     Skipped. Get it from https://www.zerotier.com/download/ and join network " + zerotierNetwork)
			return
		}
		if err := ztInstall(); err != nil {
			fmt.Println("     ! install failed: " + err.Error())
			fmt.Println("       Install ZeroTier by hand from https://www.zerotier.com/download/")
			return
		}
		fmt.Println("     ZeroTier installed.")
		waitFor(20*time.Second, ztInstalled)
	}

	if !ztJoined(zerotierNetwork) {
		fmt.Println("     Joining the shared network " + zerotierNetwork + "...")
		if err := ztJoin(zerotierNetwork); err != nil {
			fmt.Println("     ! could not join automatically: " + err.Error())
			fmt.Println("       In ZeroTier, click \"Join Network\" and enter " + zerotierNetwork)
		} else {
			waitFor(30*time.Second, func() bool { return ztJoined(zerotierNetwork) })
		}
	}

	if ztJoined(zerotierNetwork) {
		fmt.Println("     Connected to network " + zerotierNetwork + ".")
		if id := ztNodeID(); id != "" {
			fmt.Println("     This PC's ZeroTier ID is " + id)
			fmt.Println("     Your partner may have to approve it once in ZeroTier Central.")
		}
	} else {
		fmt.Println("     ! not joined yet. In ZeroTier: Join Network -> " + zerotierNetwork)
	}
}

func ztInstall() error {
	b, err := assets.ReadFile("assets/ZeroTier One.msi")
	if err != nil || len(b) == 0 {
		return fmt.Errorf("the ZeroTier installer is not included in this setup file")
	}
	tmp := filepath.Join(os.TempDir(), "ZeroTierOne-setup.msi")
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	defer os.Remove(tmp)
	ps := fmt.Sprintf(`$p = Start-Process msiexec.exe -ArgumentList '/i','"%s"','/qn','/norestart' -Verb RunAs -Wait -PassThru
exit $p.ExitCode`, tmp)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", ps)
	err = cmd.Run()
	if err != nil {
		if cmd.ProcessState != nil && (cmd.ProcessState.ExitCode() == 3010 || cmd.ProcessState.ExitCode() == 1641) {
			return nil // installed, reboot pending
		}
		return fmt.Errorf("msiexec reported a problem (%v)", err)
	}
	return nil
}

func ztJoin(network string) error {
	dir := ztCliDir()
	if dir == "" {
		return fmt.Errorf("zerotier-cli.bat was not found")
	}
	cli := filepath.Join(dir, "zerotier-cli.bat")
	ps := fmt.Sprintf(`Start-Process cmd.exe -ArgumentList '/c','"%s" join %s' -Verb RunAs -Wait`, cli, network)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", ps)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%v %s", err, lastLine(string(out)))
	}
	return nil
}

func waitFor(d time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(700 * time.Millisecond)
	}
	return ok()
}

func askYes(r *bufio.Reader, q string) bool {
	fmt.Print(q + " [Y/n] ")
	line, _ := r.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "", "y", "yes":
		return true
	}
	return false
}

// ------------------------------------------------------------------ helpers

func extract(name, dst string) error {
	b, err := assets.ReadFile(name)
	if err != nil || len(b) == 0 {
		return fmt.Errorf("%s is missing from this setup file — rebuild it with scripts\\build-installer.ps1", filepath.Base(dst))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("could not replace %s — close TerrariaSync and run setup again (%v)", filepath.Base(dst), err)
	}
	return nil
}

func askServerPath(r *bufio.Reader) string {
	fmt.Println("     TerrariaServer.exe was not found automatically.")
	fmt.Println("     Open your Terraria folder, then drag TerrariaServer.exe into this window")
	fmt.Println("     (or paste the full path) and press Enter. Leave blank to skip.")
	for i := 0; i < 3; i++ {
		fmt.Print("     > ")
		line, _ := r.ReadString('\n')
		p := strings.Trim(strings.TrimSpace(line), `"'`)
		if p == "" {
			return ""
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
		fmt.Println("     That file doesn't exist. Try again.")
	}
	return ""
}

func detectServer() string {
	home, _ := os.UserHomeDir()
	var cands []string
	cands = append(cands,
		filepath.Join(home, "Games", "Terraria-SteamRIP.com", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, "Documents", "My Games", "Terraria", "TerrariaServer.exe"),
		`C:\Program Files (x86)\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
		`C:\Program Files\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
		`C:\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
	)
	for _, g := range []string{
		filepath.Join(home, "Games", "*", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, "Games", "*", "TerrariaServer.exe"),
		filepath.Join(home, "Desktop", "*", "Terraria", "TerrariaServer.exe"),
		filepath.Join(home, "Downloads", "*", "Terraria", "TerrariaServer.exe"),
	} {
		if m, _ := filepath.Glob(g); len(m) > 0 {
			cands = append(cands, m...)
		}
	}
	for _, d := range []string{"C", "D", "E", "F", "G", "H"} {
		cands = append(cands,
			d+`:\SteamLibrary\steamapps\common\Terraria\TerrariaServer.exe`,
			d+`:\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
			d+`:\Program Files (x86)\Steam\steamapps\common\Terraria\TerrariaServer.exe`,
			d+`:\Games\Terraria\TerrariaServer.exe`,
			d+`:\Terraria\TerrariaServer.exe`,
		)
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func documentsDir() string {
	home, _ := os.UserHomeDir()
	cands := []string{
		filepath.Join(home, "Documents"),
		filepath.Join(home, "OneDrive", "Documents"),
		filepath.Join(home, "OneDriveConsumer", "Documents"),
	}
	for _, c := range cands {
		if st, err := os.Stat(filepath.Join(c, "My Games", "Terraria")); err == nil && st.IsDir() {
			return c
		}
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			return c
		}
	}
	return cands[0]
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "this-pc"
	}
	return h
}

func launch(target string) {
	cmd := exec.Command("wscript.exe", filepath.Join(target, "Start TerrariaSync.vbs"))
	cmd.Dir = target
	_ = cmd.Start()
}

func portBusy(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 800*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" && !strings.Contains(strings.ToUpper(l), "NOTICE:") {
			return l
		}
	}
	return strings.TrimSpace(s)
}

func psq(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func fail(r *bufio.Reader, interactive bool, err error) {
	fmt.Println()
	fmt.Println("Setup failed:")
	fmt.Println("  " + err.Error())
	fmt.Println()
	fmt.Println("Nothing was deleted. Fix the problem above and run setup again.")
	pause(r, interactive)
	os.Exit(1)
}

func pause(r *bufio.Reader, interactive bool) {
	if !interactive {
		return
	}
	fmt.Print("Press Enter to close this window... ")
	_, _ = r.ReadString('\n')
}
