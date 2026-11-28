package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type LocalState struct {
	BaseVersion     int    `json:"baseVersion"`
	BaseHash        string `json:"baseHash"`
	PendingRestore  bool   `json:"pendingRestore,omitempty"`
	WorldID         string `json:"worldId,omitempty"`
	LastSyncUTC     string `json:"lastSyncUtc,omitempty"`
	LastUploadUTC   string `json:"lastUploadUtc,omitempty"`
	LastDownloadUTC string `json:"lastDownloadUtc,omitempty"`
	LastError       string `json:"lastError,omitempty"`
}

type LockInfo struct {
	Owner        string `json:"owner"`
	PID          int    `json:"pid"`
	StartedAtUTC string `json:"startedAtUtc"`
	HeartbeatUTC string `json:"heartbeatUtc"`
	Version      int    `json:"version"`
	Stale        bool   `json:"stale"`
	Mine         bool   `json:"mine"`
}

type localCache struct {
	mtime int64
	size  int64
	wf    *WorldFiles
}

type App struct {
	exeDir     string
	dataDir    string
	cfgPath    string
	statePath  string
	genCfgPath string
	backupDir  string

	cfgMu sync.RWMutex
	cfg   *Config

	mu        sync.Mutex
	st        LocalState
	phase     string
	message   string
	lastError string
	busy      bool

	srv  *Server
	logs *LogStore

	localMu    sync.Mutex
	localCache *localCache

	transferMu sync.Mutex
	transfer   TransferStatus

	cloudMu       sync.Mutex
	cloudManifest *Manifest
	cloudAt       time.Time
	cloudErr      string
	cloudUsed     int64
	cloudTotal    int64
	aboutAt       time.Time
	lock          *LockInfo
}

func NewApp(exeDir string) (*App, error) {
	dataDir, err := appDataDir()
	if err != nil {
		return nil, err
	}
	a := &App{
		exeDir:     exeDir,
		dataDir:    dataDir,
		cfgPath:    filepath.Join(dataDir, "config.json"),
		statePath:  filepath.Join(dataDir, "state.json"),
		genCfgPath: filepath.Join(dataDir, "serverconfig.generated.txt"),
		backupDir:  filepath.Join(dataDir, "local-backups"),
		phase:      "idle",
	}
	_ = os.MkdirAll(a.backupDir, 0o755)

	cfg, err := LoadConfig(a.cfgPath)
	if err != nil {
		if fileExists(a.cfgPath) {
			bad := filepath.Join(dataDir, "config.invalid-"+time.Now().Format("20060102-150405")+".json")
			_ = os.Rename(a.cfgPath, bad)
		}
		cfg = DefaultConfig(exeDir)
		if err := SaveConfig(a.cfgPath, cfg); err != nil {
			return nil, fmt.Errorf("saving default config: %w", err)
		}
	}
	a.cfg = cfg

	if b, err := os.ReadFile(a.statePath); err == nil {
		_ = json.Unmarshal(b, &a.st)
	}

	a.logs = NewLogStore(dataDir)
	a.srv = NewServer(a.logs)
	a.srv.SetOnExit(a.onServerExit)
	transferHook = a.reportTransfer
	a.logs.Infof("TerrariaSync started (data: %s)", dataDir)
	return a, nil
}

func (a *App) onServerExit(code uint32, err error) {
	a.mu.Lock()
	if !a.busy {
		a.phase = "idle"
	}
	a.mu.Unlock()
}

func (a *App) Config() *Config {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	cp := *a.cfg
	cp.ExtraArgs = append([]string(nil), a.cfg.ExtraArgs...)
	return &cp
}

func (a *App) UpdateConfig(nc *Config) error {
	if err := nc.Validate(); err != nil {
		return err
	}
	a.cfgMu.Lock()
	a.cfg = nc
	a.cfgMu.Unlock()
	if err := SaveConfig(a.cfgPath, nc); err != nil {
		return err
	}
	a.logs.Infof("Settings saved.")
	a.invalidateLocalCache()
	go a.refreshCloud(context.Background())
	return nil
}

func (a *App) begin(phase, msg string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return false
	}
	a.busy = true
	a.phase = phase
	a.message = msg
	a.lastError = ""
	return true
}

func (a *App) setPhase(phase, msg string) {
	a.mu.Lock()
	a.phase = phase
	a.message = msg
	a.mu.Unlock()
}

func (a *App) finish() {
	a.mu.Lock()
	a.busy = false
	a.message = ""
	if a.srv.Running() {
		a.phase = "running"
	} else if a.phase != "error" {
		a.phase = "idle"
	}
	a.mu.Unlock()
	a.clearTransfer()
}

func (a *App) failOp(err error) {
	a.mu.Lock()
	a.busy = false
	a.phase = "error"
	a.message = ""
	a.lastError = err.Error()
	a.mu.Unlock()
	a.clearTransfer()
	a.logs.Errorf("%v", err)
	a.mutateState(func(s *LocalState) { s.LastError = err.Error() })
}

// reportTransfer receives progress samples from the rclone backend.
func (a *App) reportTransfer(st TransferStats) {
	pct := 0
	if st.Total > 0 {
		pct = int(float64(st.Bytes) * 100 / float64(st.Total))
		if pct > 100 {
			pct = 100
		}
	}
	a.transferMu.Lock()
	a.transfer = TransferStatus{
		Active:    !st.Done,
		Direction: st.Direction,
		Bytes:     st.Bytes,
		Total:     st.Total,
		Percent:   pct,
		Speed:     st.Speed,
		ETA:       st.ETA,
	}
	a.transferMu.Unlock()
}

func (a *App) clearTransfer() {
	a.transferMu.Lock()
	a.transfer = TransferStatus{}
	a.transferMu.Unlock()
}

func (a *App) transferStatus() TransferStatus {
	a.transferMu.Lock()
	defer a.transferMu.Unlock()
	return a.transfer
}

func (a *App) getState() LocalState {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.st
}

func (a *App) mutateState(fn func(*LocalState)) {
	a.mu.Lock()
	fn(&a.st)
	b, _ := json.MarshalIndent(&a.st, "", "  ")
	a.mu.Unlock()
	_ = writeFileAtomic(a.statePath, b)
}

func (a *App) setState(version int, hash string) {
	a.mutateState(func(s *LocalState) {
		s.BaseVersion = version
		s.BaseHash = hash
		s.PendingRestore = false
		s.LastSyncUTC = nowUTC()
	})
	a.invalidateLocalCache()
}

func (a *App) invalidateLocalCache() {
	a.localMu.Lock()
	a.localCache = nil
	a.localMu.Unlock()
}

// ---------------------------------------------------------------- operations

func (a *App) StartServer(offline bool) error {
	if a.srv.Running() {
		return errors.New("the server is already running")
	}
	if !a.begin("syncing", "Checking the cloud copy…") {
		return errors.New("another operation is already running")
	}
	go func() {
		defer a.finish()
		ctx := context.Background()
		cfg := a.Config()

		if offline {
			a.logs.Warnf("Starting WITHOUT syncing. Anything you build will only be uploaded the next time the cloud is reachable.")
			a.mutateState(func(s *LocalState) { s.BaseHash = "" })
		} else {
			if err := a.syncBeforeStart(ctx); err != nil {
				a.failOp(err)
				return
			}
			cfg = a.Config()
		}

		if err := cfg.Validate(); err != nil {
			a.failOp(err)
			return
		}
		a.setPhase("starting", "Starting the server…")
		if err := writeServerConfig(a.genCfgPath, cfg); err != nil {
			a.failOp(err)
			return
		}
		if err := a.srv.Start(ctx, cfg, a.genCfgPath); err != nil {
			a.failOp(err)
			return
		}
		a.writeLock()
		go a.heartbeatLoop()
		a.refreshCloud(ctx)
	}()
	return nil
}

func (a *App) StopServer() error {
	if !a.srv.Running() {
		return errors.New("the server is not running")
	}
	if !a.begin("stopping", "Saving the world…") {
		return errors.New("another operation is already running")
	}
	go func() {
		defer a.finish()
		defer a.deleteLock()
		ctx := context.Background()
		_ = a.srv.Stop(ctx)
		a.setPhase("uploading", "Uploading the world…")
		if err := a.syncAfterStop(ctx); err != nil {
			a.failOp(err)
			return
		}
		a.refreshCloud(ctx)
	}()
	return nil
}

func (a *App) SyncNow() error {
	if a.srv.Running() {
		return errors.New("stop the server before syncing")
	}
	if !a.begin("syncing", "Syncing with the cloud…") {
		return errors.New("another operation is already running")
	}
	go func() {
		defer a.finish()
		ctx := context.Background()
		if err := a.syncBeforeStart(ctx); err != nil {
			a.failOp(err)
			return
		}
		a.refreshCloud(ctx)
	}()
	return nil
}

func (a *App) BackupNow(label string) error {
	if !a.begin("uploading", "Saving and uploading the backup…") {
		return errors.New("another operation is already running")
	}
	go func() {
		defer a.finish()
		if err := a.backupNow(context.Background(), label); err != nil {
			a.failOp(err)
			return
		}
	}()
	return nil
}

func (a *App) RestoreBackup(name string) error {
	if a.srv.Running() {
		return errors.New("stop the server before restoring a backup")
	}
	if !a.begin("restoring", "Restoring backup…") {
		return errors.New("another operation is already running")
	}
	go func() {
		defer a.finish()
		if err := a.restoreBackup(context.Background(), name); err != nil {
			a.failOp(err)
		}
	}()
	return nil
}

func (a *App) InitCloud() error {
	if !a.begin("uploading", "Initializing the cloud…") {
		return errors.New("another operation is already running")
	}
	go func() {
		defer a.finish()
		if err := a.initCloud(context.Background()); err != nil {
			a.failOp(err)
		}
	}()
	return nil
}

// ---------------------------------------------------------------- sync core

func (a *App) syncBeforeStart(ctx context.Context) error {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		return fmt.Errorf("cloud storage is not configured yet — open Settings and connect Google Drive")
	}
	m, err := cloud.GetManifest(ctx)
	hasCloud := err == nil
	if err != nil && !errors.Is(err, ErrNoManifest) {
		return fmt.Errorf("could not reach the cloud: %w", err)
	}

	local, localErr := hashWorldFiles(cfg.WorldFiles())
	st := a.getState()

	if !hasCloud {
		if localErr != nil {
			return fmt.Errorf("there is no world file on this PC and nothing in the cloud yet — check the world folder and world name in Settings")
		}
		a.logs.Add("info", "The cloud has no world yet — uploading this PC's world as v1.")
		return a.uploadCurrent(ctx, cloud, cfg, nil, local, "initial upload")
	}
	a.cacheManifest(m)

	if localErr != nil {
		a.logs.Infof("No local world found — downloading cloud v%d.", m.Version)
		return a.downloadVersion(ctx, cloud, cfg, m, "missing-local")
	}

	if st.PendingRestore {
		a.logs.Add("info", "A backup was restored on this PC — uploading it as a new version.")
		return a.uploadCurrent(ctx, cloud, cfg, m, local, "restored backup")
	}

	if st.BaseHash == "" {
		if local.Aggregate == m.Aggregate() {
			a.setState(m.Version, m.Aggregate())
			a.logs.Infof("Already in sync at v%d.", m.Version)
			return nil
		}
		a.logs.Infof("First sync on this PC — downloading cloud v%d. Your current world file is kept in local-backups.", m.Version)
		return a.downloadVersion(ctx, cloud, cfg, m, "first-sync")
	}

	if local.Aggregate != st.BaseHash {
		if m.Aggregate() == st.BaseHash {
			a.logs.Infof("This PC has unsynced changes — uploading as v%d.", m.Version+1)
			return a.uploadCurrent(ctx, cloud, cfg, m, local, "local changes")
		}
		a.logs.Warnf("Cloud is v%d but this PC also has unsynced changes. Keeping this PC's world and uploading it as v%d. The cloud copy is saved in local-backups.", m.Version, m.Version+1)
		_ = a.stashCloud(ctx, cloud, cfg, m)
		return a.uploadCurrent(ctx, cloud, cfg, m, local, "local changes (cloud diverged)")
	}

	if m.Aggregate() != st.BaseHash {
		a.logs.Infof("The cloud has a newer version (v%d) — downloading it.", m.Version)
		return a.downloadVersion(ctx, cloud, cfg, m, "cloud-newer")
	}

	a.logs.Infof("Already up to date at v%d.", m.Version)
	a.mutateState(func(s *LocalState) { s.LastSyncUTC = nowUTC() })
	return nil
}

func (a *App) syncAfterStop(ctx context.Context) error {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		return fmt.Errorf("the world could not be uploaded: cloud storage is not configured")
	}
	local, err := hashWorldFiles(cfg.WorldFiles())
	if err != nil {
		return fmt.Errorf("reading the world after shutdown: %w", err)
	}
	st := a.getState()
	if st.BaseVersion > 0 && local.Aggregate == st.BaseHash && !st.PendingRestore {
		a.logs.Add("info", "World is unchanged since the last upload — nothing to upload.")
		return nil
	}
	m, err := cloud.GetManifest(ctx)
	if errors.Is(err, ErrNoManifest) {
		return a.uploadCurrent(ctx, cloud, cfg, nil, local, "session ended")
	}
	if err != nil {
		return fmt.Errorf("the world could not be uploaded: %w", err)
	}
	return a.uploadCurrent(ctx, cloud, cfg, m, local, "session ended")
}

func (a *App) uploadCurrent(ctx context.Context, cloud CloudStore, cfg *Config, base *Manifest, local *WorldFiles, note string) error {
	version := 1
	if base != nil {
		version = base.Version + 1
	}

	var m Manifest
	if base != nil {
		m = *base
		m.History = append([]VersionEntry(nil), base.History...)
		m.Backups = append([]BackupEntry(nil), base.Backups...)
	}
	m.Schema = manifestSchema
	if m.WorldID == "" {
		m.WorldID = newID()
	}
	m.WorldName = cfg.WorldName
	m.Version = version
	m.Files = local.Files
	m.UpdatedAtUTC = nowUTC()
	m.UpdatedBy = cfg.Nickname
	if b := a.srv.Build(); b != "" {
		m.ServerBuild = b
	}
	m.pushHistory(VersionEntry{
		Version: version,
		AtUTC:   m.UpdatedAtUTC,
		By:      cfg.Nickname,
		Size:    local.TotalSize,
		SHA256:  local.Aggregate,
		Note:    note,
	})

	a.logs.Infof("Uploading v%d (%s)…", version, humanSize(local.TotalSize))
	if err := cloud.UploadFiles(ctx, cfg.WorldDir, local.Files); err != nil {
		return err
	}
	for _, f := range local.Files {
		if err := cloud.VerifyFile(ctx, "current/"+f.Name, f); err != nil {
			return err
		}
	}

	every := cfg.BackupEveryOrDefault()
	if version%every == 0 {
		be, err := a.makeBackupEntry(ctx, cloud, cfg, version, "auto", "")
		if err != nil {
			return fmt.Errorf("world uploaded, but the automatic backup failed: %w", err)
		}
		m.addBackup(*be)
		a.logs.Infof("Automatic backup created: %s", be.Name)
	}

	// The manifest is written last: it is the commit point.
	if err := cloud.PutManifest(ctx, &m); err != nil {
		return fmt.Errorf("the world files uploaded, but the manifest could not be updated: %w", err)
	}

	a.setState(version, local.Aggregate)
	a.mutateState(func(s *LocalState) {
		s.LastUploadUTC = nowUTC()
		s.WorldID = m.WorldID
		s.LastError = ""
	})
	a.cacheManifest(&m)
	a.logs.Add("success", fmt.Sprintf("Uploaded v%d.", version))
	return nil
}

func (a *App) downloadVersion(ctx context.Context, cloud CloudStore, cfg *Config, m *Manifest, reason string) error {
	tmp, err := os.MkdirTemp(a.dataDir, "download-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	a.logs.Infof("Downloading v%d…", m.Version)
	if err := cloud.DownloadFiles(ctx, tmp, m.Files); err != nil {
		return err
	}
	paths := make([]string, 0, len(m.Files))
	for _, f := range m.Files {
		paths = append(paths, filepath.Join(tmp, f.Name))
	}
	dl, err := hashWorldFiles(paths)
	if err != nil {
		return fmt.Errorf("checking the downloaded world: %w", err)
	}
	if dl.Aggregate != m.Aggregate() {
		return errors.New("the downloaded world does not match the cloud checksum — aborted, nothing was changed")
	}

	if err := a.stashLocal("before-" + reason); err != nil {
		a.logs.Warnf("Could not keep a local copy: %v", err)
	}
	for _, f := range m.Files {
		if err := copyFile(filepath.Join(tmp, f.Name), filepath.Join(cfg.WorldDir, f.Name)); err != nil {
			return fmt.Errorf("installing the downloaded world: %w", err)
		}
	}
	a.setState(m.Version, m.Aggregate())
	a.mutateState(func(s *LocalState) { s.LastDownloadUTC = nowUTC() })
	a.logs.Add("success", fmt.Sprintf("Downloaded v%d.", m.Version))
	return nil
}

func (a *App) makeBackupEntry(ctx context.Context, cloud CloudStore, cfg *Config, version int, kind, label string) (*BackupEntry, error) {
	at := time.Now()
	name := backupFolderName(version, at, kind, label)
	tmp, err := os.MkdirTemp(a.dataDir, "backup-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	// Copy first, then hash the copy: a stable snapshot even if the server is still running.
	var paths []string
	for _, p := range cfg.WorldFiles() {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		dst := filepath.Join(tmp, filepath.Base(p))
		if err := copyFile(p, dst); err != nil {
			return nil, err
		}
		paths = append(paths, dst)
	}
	wf, err := hashWorldFiles(paths)
	if err != nil {
		return nil, err
	}
	if err := cloud.UploadDir(ctx, tmp, "backups/"+name); err != nil {
		return nil, err
	}
	return &BackupEntry{
		Name:    name,
		Version: version,
		AtUTC:   at.UTC().Format(time.RFC3339),
		By:      cfg.Nickname,
		Kind:    kind,
		Label:   label,
		Size:    wf.TotalSize,
		Files:   wf.Files,
	}, nil
}

func (a *App) backupNow(ctx context.Context, label string) error {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		return fmt.Errorf("cloud storage is not configured yet")
	}
	m, err := cloud.GetManifest(ctx)
	if errors.Is(err, ErrNoManifest) {
		return errors.New("the cloud has no world yet — start the server once to upload v1 first")
	}
	if err != nil {
		return fmt.Errorf("could not reach the cloud: %w", err)
	}
	if a.srv.Running() {
		a.logs.Add("info", "Saving the world before making the backup…")
		if err := a.srv.SaveNow(ctx, 3*time.Minute); err != nil {
			return fmt.Errorf("could not save the world before the backup: %w", err)
		}
	}
	be, err := a.makeBackupEntry(ctx, cloud, cfg, m.Version, "manual", label)
	if err != nil {
		return err
	}
	m.addBackup(*be)
	if err := cloud.PutManifest(ctx, m); err != nil {
		return err
	}
	a.cacheManifest(m)
	a.logs.Add("success", "Manual backup uploaded: "+be.Name)
	return nil
}

func (a *App) restoreBackup(ctx context.Context, name string) error {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		return fmt.Errorf("cloud storage is not configured yet")
	}
	m, err := cloud.GetManifest(ctx)
	if err != nil {
		return fmt.Errorf("could not read the cloud manifest: %w", err)
	}
	be, ok := m.findBackup(name)
	if !ok {
		return fmt.Errorf("backup %q not found", name)
	}

	tmp, err := os.MkdirTemp(a.dataDir, "restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	a.logs.Infof("Downloading backup %s…", name)
	if err := cloud.DownloadDir(ctx, "backups/"+name, tmp); err != nil {
		return err
	}
	for _, f := range be.Files {
		got, err := hashFile(filepath.Join(tmp, f.Name))
		if err != nil {
			return fmt.Errorf("backup is incomplete (%s): %w", f.Name, err)
		}
		if got.SHA256 != f.SHA256 {
			return fmt.Errorf("backup %s is corrupt (checksum mismatch on %s)", name, f.Name)
		}
	}

	if err := a.stashLocal("before-restore"); err != nil {
		a.logs.Warnf("Could not keep a local copy: %v", err)
	}
	for _, f := range be.Files {
		if err := copyFile(filepath.Join(tmp, f.Name), filepath.Join(cfg.WorldDir, f.Name)); err != nil {
			return fmt.Errorf("installing the backup: %w", err)
		}
	}

	a.mutateState(func(s *LocalState) {
		s.BaseVersion = m.Version
		s.BaseHash = ""
		s.PendingRestore = true
	})
	a.invalidateLocalCache()
	a.logs.Add("success", fmt.Sprintf("Restored backup %s. It will be uploaded as v%d the next time the server starts.", name, m.Version+1))
	return nil
}

func (a *App) initCloud(ctx context.Context) error {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		return fmt.Errorf("cloud storage is not configured yet")
	}
	m, err := cloud.GetManifest(ctx)
	if err == nil {
		return fmt.Errorf("the cloud already holds a world (v%d) — just press Start to sync with it", m.Version)
	}
	if !errors.Is(err, ErrNoManifest) {
		return fmt.Errorf("could not reach the cloud: %w", err)
	}
	local, err := hashWorldFiles(cfg.WorldFiles())
	if err != nil {
		return fmt.Errorf("reading the local world: %w", err)
	}
	return a.uploadCurrent(ctx, cloud, cfg, nil, local, "initial upload")
}

// ---------------------------------------------------------------- local safety copies

func (a *App) stashLocal(label string) error {
	cfg := a.Config()
	name := time.Now().UTC().Format("20060102-150405") + "_" + sanitizeLabel(label)
	dst := filepath.Join(a.backupDir, name)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, p := range cfg.WorldFiles() {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if err := copyFile(p, filepath.Join(dst, filepath.Base(p))); err != nil {
			return err
		}
	}
	a.logs.Infof("Kept a local safety copy in local-backups/%s", name)
	a.pruneLocalBackups(40)
	return nil
}

func (a *App) stashCloud(ctx context.Context, cloud CloudStore, cfg *Config, m *Manifest) error {
	name := time.Now().UTC().Format("20060102-150405") + "_cloud-v" + fmt.Sprint(m.Version)
	dst := filepath.Join(a.backupDir, name)
	if err := cloud.DownloadDir(ctx, "current", dst); err != nil {
		return err
	}
	a.logs.Infof("Kept a copy of the cloud world in local-backups/%s", name)
	return nil
}

func (a *App) pruneLocalBackups(keep int) {
	entries, err := os.ReadDir(a.backupDir)
	if err != nil {
		return
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	if len(dirs) <= keep {
		return
	}
	sort.Strings(dirs)
	for _, d := range dirs[:len(dirs)-keep] {
		_ = os.RemoveAll(filepath.Join(a.backupDir, d))
	}
}

// ---------------------------------------------------------------- cloud cache

func (a *App) cacheManifest(m *Manifest) {
	a.cloudMu.Lock()
	a.cloudManifest = m
	a.cloudAt = time.Now()
	a.cloudErr = ""
	a.cloudMu.Unlock()
}

func (a *App) refreshCloud(ctx context.Context) {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		a.cloudMu.Lock()
		a.cloudManifest = nil
		a.cloudErr = "Cloud storage is not configured yet."
		a.cloudMu.Unlock()
		return
	}
	m, err := cloud.GetManifest(ctx)
	a.cloudMu.Lock()
	switch {
	case err == nil:
		a.cloudManifest = m
		a.cloudAt = time.Now()
		a.cloudErr = ""
	case errors.Is(err, ErrNoManifest):
		a.cloudManifest = nil
		a.cloudAt = time.Now()
		a.cloudErr = ""
	default:
		a.cloudErr = err.Error()
	}
	a.cloudMu.Unlock()

	if time.Since(a.aboutAt) > 5*time.Minute {
		if used, total, err := cloud.About(ctx); err == nil {
			a.cloudMu.Lock()
			a.cloudUsed, a.cloudTotal = used, total
			a.aboutAt = time.Now()
			a.cloudMu.Unlock()
		}
	}

	if l := a.readLock(ctx, cloud, cfg); l != nil {
		a.cloudMu.Lock()
		a.lock = l
		a.cloudMu.Unlock()
	} else {
		a.cloudMu.Lock()
		a.lock = nil
		a.cloudMu.Unlock()
	}
}

func (a *App) cloudSnapshot() (*Manifest, time.Time, string, int64, int64, *LockInfo) {
	a.cloudMu.Lock()
	defer a.cloudMu.Unlock()
	return a.cloudManifest, a.cloudAt, a.cloudErr, a.cloudUsed, a.cloudTotal, a.lock
}

func (a *App) isBusy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

func (a *App) Background() {
	go func() {
		time.Sleep(3 * time.Second)
		for {
			if !a.isBusy() {
				a.refreshCloud(context.Background())
			}
			time.Sleep(90 * time.Second)
		}
	}()
}

// ---------------------------------------------------------------- lock

func (a *App) writeLock() {
	cfg := a.Config()
	now := nowUTC()
	l := LockInfo{
		Owner:        cfg.Nickname,
		PID:          a.srv.PID(),
		StartedAtUTC: now,
		HeartbeatUTC: now,
		Version:      a.getState().BaseVersion,
	}
	b, _ := json.MarshalIndent(&l, "", "  ")
	cloud, err := newCloud(cfg)
	if err != nil {
		return
	}
	if err := cloud.PutText(context.Background(), "lock.json", string(b)); err != nil {
		a.logs.Warnf("Could not write the hosting lock: %v", err)
	}
	a.cloudMu.Lock()
	l.Mine = true
	a.lock = &l
	a.cloudMu.Unlock()
}

func (a *App) heartbeatLoop() {
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for range t.C {
		if !a.srv.Running() {
			return
		}
		a.writeLock()
	}
}

func (a *App) deleteLock() {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		return
	}
	if err := cloud.DeleteFile(context.Background(), "lock.json"); err != nil {
		a.logs.Warnf("Could not release the hosting lock: %v", err)
	}
	a.cloudMu.Lock()
	a.lock = nil
	a.cloudMu.Unlock()
}

func (a *App) readLock(ctx context.Context, cloud CloudStore, cfg *Config) *LockInfo {
	txt, err := cloud.GetText(ctx, "lock.json")
	if err != nil {
		return nil
	}
	var l LockInfo
	if err := json.Unmarshal([]byte(txt), &l); err != nil {
		return nil
	}
	l.Mine = l.Owner == cfg.Nickname
	if t, err := time.Parse(time.RFC3339, l.HeartbeatUTC); err == nil {
		l.Stale = time.Since(t) > 15*time.Minute
	}
	if l.Mine && !a.srv.Running() {
		// Stale lock left behind by a crash of this same PC.
		return &l
	}
	return &l
}

// ---------------------------------------------------------------- status

type LocalStatus struct {
	Exists     bool   `json:"exists"`
	Version    int    `json:"version"`
	Hash       string `json:"hash"`
	ShortHash  string `json:"shortHash"`
	Dirty      bool   `json:"dirty"`
	Size       int64  `json:"size"`
	ModTimeUTC string `json:"modTimeUtc"`
	Path       string `json:"path"`
}

type CloudStatus struct {
	Configured bool   `json:"configured"`
	OK         bool   `json:"ok"`
	Error      string `json:"error"`
	Version    int    `json:"version"`
	Hash       string `json:"hash"`
	ShortHash  string `json:"shortHash"`
	By         string `json:"by"`
	AtUTC      string `json:"atUtc"`
	Build      string `json:"build"`
	Used       int64  `json:"used"`
	Total      int64  `json:"total"`
	Backend    string `json:"backend"`
	Remote     string `json:"remote"`
	AgeSec     int64  `json:"ageSec"`
}

type JoinStatus struct {
	IPs      []string `json:"ips"`
	ZeroTier []string `json:"zeroTier"`
	Port     int      `json:"port"`
	Address  string   `json:"address"`
}

// TransferStatus is the live upload/download progress shown in the UI.
type TransferStatus struct {
	Active    bool    `json:"active"`
	Direction string  `json:"direction"`
	Bytes     int64   `json:"bytes"`
	Total     int64   `json:"total"`
	Percent   int     `json:"percent"`
	Speed     float64 `json:"speed"`
	ETA       int     `json:"eta"`
}

type Paths struct {
	DataDir    string `json:"dataDir"`
	Config     string `json:"config"`
	WorldDir   string `json:"worldDir"`
	WorldFile  string `json:"worldFile"`
	LocalSaves string `json:"localBackups"`
	Logs       string `json:"logs"`
}

type Status struct {
	Phase       string         `json:"phase"`
	Message     string         `json:"message"`
	Busy        bool           `json:"busy"`
	Running     bool           `json:"running"`
	PID         int            `json:"pid"`
	UptimeSec   int64          `json:"uptimeSec"`
	Players     []string       `json:"players"`
	ServerBuild string         `json:"serverBuild"`
	Local       LocalStatus    `json:"local"`
	Cloud       CloudStatus    `json:"cloud"`
	Transfer    TransferStatus `json:"transfer"`
	Join        JoinStatus     `json:"join"`
	Lock        *LockInfo      `json:"lock"`
	LastError   string         `json:"lastError"`
	Config      *Config        `json:"config"`
	Paths       Paths          `json:"paths"`
	State       LocalState     `json:"state"`
}

func (a *App) Status() *Status {
	cfg := a.Config()
	st := a.getState()

	a.mu.Lock()
	phase := a.phase
	msg := a.message
	busy := a.busy
	lastErr := a.lastError
	a.mu.Unlock()

	local := a.localStatus(cfg, st)
	m, at, cerr, used, total, lock := a.cloudSnapshot()

	cs := CloudStatus{
		Configured: cfg.RcloneRemote != "" && cfg.RcloneExe != "",
		Used:       used,
		Total:      total,
		Backend:    cfg.CloudBackend,
		Remote:     cfg.RcloneRemote,
		Error:      cerr,
	}
	if cfg.CloudBackend == "local" {
		cs.Configured = cfg.LocalCloudDir != ""
		cs.Remote = cfg.LocalCloudDir
	}
	if m != nil {
		cs.OK = true
		cs.Version = m.Version
		cs.Hash = m.Aggregate()
		cs.ShortHash = shortHash(cs.Hash)
		cs.By = m.UpdatedBy
		cs.AtUTC = m.UpdatedAtUTC
		cs.Build = m.ServerBuild
		cs.AgeSec = int64(time.Since(at).Seconds())
	} else if cerr == "" {
		cs.OK = true
	}

	ips, zt := localIPs()
	port := cfg.PortOrDefault()
	addr := ""
	if len(zt) > 0 {
		addr = fmt.Sprintf("%s:%d", zt[0], port)
	} else if len(ips) > 0 {
		addr = fmt.Sprintf("%s:%d", ips[0], port)
	}

	return &Status{
		Phase:       phase,
		Message:     msg,
		Busy:        busy,
		Running:     a.srv.Running(),
		PID:         a.srv.PID(),
		UptimeSec:   int64(a.srv.Uptime().Seconds()),
		Players:     a.srv.Players(),
		ServerBuild: a.srv.Build(),
		Local:       local,
		Cloud:       cs,
		Transfer:    a.transferStatus(),
		Join:        JoinStatus{IPs: ips, ZeroTier: zt, Port: port, Address: addr},
		Lock:        lock,
		LastError:   lastErr,
		Config:      cfg,
		State:       st,
		Paths: Paths{
			DataDir:    a.dataDir,
			Config:     a.cfgPath,
			WorldDir:   cfg.WorldDir,
			WorldFile:  cfg.WorldPath(),
			LocalSaves: a.backupDir,
			Logs:       filepath.Join(a.dataDir, "logs"),
		},
	}
}

func (a *App) localStatus(cfg *Config, st LocalState) LocalStatus {
	ls := LocalStatus{Path: cfg.WorldPath(), Version: st.BaseVersion}
	info, err := os.Stat(cfg.WorldPath())
	if err != nil {
		return ls
	}
	ls.Exists = true
	ls.Size = info.Size()
	ls.ModTimeUTC = info.ModTime().UTC().Format(time.RFC3339)

	a.localMu.Lock()
	if c := a.localCache; c != nil && c.mtime == info.ModTime().UnixNano() && c.size == info.Size() {
		ls.Hash = c.wf.Aggregate
		ls.ShortHash = shortHash(ls.Hash)
		ls.Dirty = st.BaseHash == "" || ls.Hash != st.BaseHash
		a.localMu.Unlock()
		return ls
	}
	a.localMu.Unlock()

	wf, err := hashWorldFiles(cfg.WorldFiles())
	if err != nil {
		return ls
	}
	a.localMu.Lock()
	a.localCache = &localCache{mtime: info.ModTime().UnixNano(), size: info.Size(), wf: wf}
	a.localMu.Unlock()

	ls.Hash = wf.Aggregate
	ls.ShortHash = shortHash(ls.Hash)
	ls.Size = wf.TotalSize
	ls.Dirty = st.BaseHash == "" || ls.Hash != st.BaseHash
	return ls
}

// ---------------------------------------------------------------- helpers

func localIPs() (all []string, zt []string) {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := strings.ToLower(iface.Name)
		isZT := strings.Contains(name, "zerotier") || strings.HasPrefix(name, "zt")
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipnet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipnet.IP.To4()
			if ip4 == nil || ip4.IsLoopback() || ip4.IsLinkLocalUnicast() {
				continue
			}
			s := ip4.String()
			all = append(all, s)
			if isZT {
				zt = append(zt, s)
			}
		}
	}
	sort.Strings(all)
	sort.Strings(zt)
	return all, zt
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
