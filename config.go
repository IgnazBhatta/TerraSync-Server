package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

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
	CloudBackend  string   `json:"cloudBackend"` // "rclone" or "local"
	RcloneExe     string   `json:"rcloneExe"`
	RcloneRemote  string   `json:"rcloneRemote"` // e.g. gdrive:TerrariaSync
	LocalCloudDir string   `json:"localCloudDir"`
	BackupEvery   int      `json:"backupEvery"`
	ListenAddr    string   `json:"listenAddr"`
	OpenBrowser   bool     `json:"openBrowser"`
}

func (c *Config) WorldPath() string {
	return filepath.Join(c.WorldDir, c.WorldName+".wld")
}

// WorldFiles returns the world files that take part in sync (in a stable order).
func (c *Config) WorldFiles() []string {
	base := filepath.Join(c.WorldDir, c.WorldName)
	out := []string{base + ".wld"}
	if _, err := os.Stat(base + ".twld"); err == nil {
		out = append(out, base+".twld")
	}
	return out
}

func (c *Config) WorldFileNames() []string {
	var out []string
	for _, p := range c.WorldFiles() {
		out = append(out, filepath.Base(p))
	}
	return out
}

func (c *Config) BackupEveryOrDefault() int {
	if c.BackupEvery <= 0 {
		return 5
	}
	return c.BackupEvery
}

func (c *Config) PortOrDefault() int {
	if c.Port <= 0 {
		return 7777
	}
	return c.Port
}

func (c *Config) MaxPlayersOrDefault() int {
	if c.MaxPlayers <= 0 {
		return 8
	}
	return c.MaxPlayers
}

func (c *Config) AutosaveOrDefault() int {
	if c.AutosaveMin <= 0 {
		return 3
	}
	return c.AutosaveMin
}

func (c *Config) Validate() error {
	if strings.TrimSpace(c.WorldName) == "" {
		return fmt.Errorf("world name is empty")
	}
	if c.ServerExe == "" {
		return fmt.Errorf("TerrariaServer.exe path is not set")
	}
	if st, err := os.Stat(c.ServerExe); err != nil || st.IsDir() {
		return fmt.Errorf("TerrariaServer.exe not found at %s", c.ServerExe)
	}
	if c.WorldDir == "" {
		return fmt.Errorf("world folder is not set")
	}
	if st, err := os.Stat(c.WorldDir); err != nil || !st.IsDir() {
		return fmt.Errorf("world folder not found at %s", c.WorldDir)
	}
	if _, err := os.Stat(c.WorldPath()); err != nil {
		return fmt.Errorf("world file not found: %s", c.WorldPath())
	}
	if c.CloudBackend == "rclone" {
		if c.RcloneRemote == "" || !strings.Contains(c.RcloneRemote, ":") {
			return fmt.Errorf("cloud remote is not set (expected something like gdrive:TerrariaSync)")
		}
		if c.RcloneExe == "" {
			return fmt.Errorf("rclone.exe not found")
		}
	} else if c.CloudBackend == "local" {
		if c.LocalCloudDir == "" {
			return fmt.Errorf("local cloud folder is not set")
		}
	}
	return nil
}

func LoadConfig(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func SaveConfig(path string, c *Config) error {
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

func appDataDir() (string, error) {
	if p := os.Getenv("TERRASYNC_DATA_DIR"); p != "" {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return "", err
		}
		return p, nil
	}
	d := os.Getenv("LOCALAPPDATA")
	if d == "" {
		d, _ = os.UserConfigDir()
	}
	if d == "" {
		home, _ := os.UserHomeDir()
		d = filepath.Join(home, ".config")
	}
	p := filepath.Join(d, "TerrariaSync")
	if err := os.MkdirAll(p, 0o755); err != nil {
		return "", err
	}
	return p, nil
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown-pc"
	}
	return strings.ToLower(h)
}

func detectWorldName(worldDir string) string {
	entries, err := os.ReadDir(worldDir)
	if err != nil {
		return ""
	}
	type cand struct {
		name string
		mod  int64
	}
	var cands []cand
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".wld") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		cands = append(cands, cand{strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), info.ModTime().UnixNano()})
	}
	if len(cands) == 0 {
		return ""
	}
	best := cands[0]
	for _, c := range cands[1:] {
		if c.mod > best.mod {
			best = c
		}
	}
	return best.name
}

func DefaultConfig(exeDir string) *Config {
	return &Config{
		Nickname:     hostname(),
		ServerExe:    detectServerExe(),
		WorldDir:     detectWorldDir(),
		WorldName:    detectWorldName(detectWorldDir()),
		Port:         7777,
		MaxPlayers:   8,
		AutosaveMin:  3,
		CloudBackend: "rclone",
		RcloneExe:    detectRclone(exeDir),
		RcloneRemote: "gdrive:TerrariaSync",
		BackupEvery:  5,
		ListenAddr:   "127.0.0.1:8720",
		OpenBrowser:  true,
	}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// serverPath rewrites a filesystem path for the server process. A Windows
// TerrariaServer.exe running under Wine sees the Linux filesystem as drive Z:.
func (c *Config) serverPath(p string) string {
	if runtime.GOOS == "windows" {
		return p
	}
	if strings.EqualFold(filepath.Ext(c.ServerExe), ".exe") {
		return "Z:" + strings.ReplaceAll(p, "/", `\`)
	}
	return p
}

func isWindows() bool { return runtime.GOOS == "windows" }
