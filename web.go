package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

func (a *App) Routes() http.Handler {
	mux := http.NewServeMux()

	sub, _ := fs.Sub(webFS, "web")
	mux.Handle("/", http.FileServer(http.FS(sub)))

	mux.HandleFunc("/api/status", a.hStatus)
	mux.HandleFunc("/api/log", a.hLog)
	mux.HandleFunc("/api/versions", a.hVersions)
	mux.HandleFunc("/api/start", a.hStart)
	mux.HandleFunc("/api/stop", a.hStop)
	mux.HandleFunc("/api/sync", a.hSync)
	mux.HandleFunc("/api/backup", a.hBackup)
	mux.HandleFunc("/api/restore", a.hRestore)
	mux.HandleFunc("/api/cloud/init", a.hCloudInit)
	mux.HandleFunc("/api/cloud/test", a.hCloudTest)
	mux.HandleFunc("/api/config", a.hConfig)
	mux.HandleFunc("/api/pick", a.hPick)
	mux.HandleFunc("/api/open", a.hOpen)
	mux.HandleFunc("/api/rclone-config", a.hRcloneConfig)
	mux.HandleFunc("/api/quit", a.hQuit)

	return a.withRecovery(mux)
}

func (a *App) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				a.logs.Errorf("panic in %s: %v", r.URL.Path, rec)
				writeJSON(w, 500, map[string]any{"error": fmt.Sprint(rec)})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]any{"error": err.Error()})
}

func decodeBody(r *http.Request, v any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	return dec.Decode(v)
}

func (a *App) hStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, a.Status())
}

func (a *App) hLog(w http.ResponseWriter, r *http.Request) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	lines, last := a.logs.Since(since)
	writeJSON(w, 200, map[string]any{"lines": lines, "last": last})
}

func (a *App) hVersions(w http.ResponseWriter, r *http.Request) {
	_, _, cerr, _, _, _ := a.cloudSnapshot()
	m, _, _, _, _, _ := a.cloudSnapshot()
	if m == nil && cerr == "" {
		a.refreshCloud(r.Context())
		m, _, cerr, _, _, _ = a.cloudSnapshot()
	}
	if m == nil {
		writeJSON(w, 200, map[string]any{
			"initialized": false,
			"error":       cerr,
			"current":     nil,
			"history":     []VersionEntry{},
			"backups":     []BackupEntry{},
		})
		return
	}
	writeJSON(w, 200, map[string]any{
		"initialized": true,
		"error":       "",
		"current": map[string]any{
			"version": m.Version,
			"hash":    m.Aggregate(),
			"by":      m.UpdatedBy,
			"atUtc":   m.UpdatedAtUTC,
			"build":   m.ServerBuild,
			"size":    m.TotalSize(),
		},
		"history": m.History,
		"backups": m.Backups,
	})
}

func (a *App) hStart(w http.ResponseWriter, r *http.Request) {
	offline := r.URL.Query().Get("offline") == "1"
	if err := a.StartServer(offline); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (a *App) hStop(w http.ResponseWriter, r *http.Request) {
	if err := a.StopServer(); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (a *App) hSync(w http.ResponseWriter, r *http.Request) {
	if err := a.SyncNow(); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (a *App) hBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Label string `json:"label"`
	}
	_ = decodeBody(r, &req)
	if err := a.BackupNow(req.Label); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (a *App) hRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if err := decodeBody(r, &req); err != nil || req.Name == "" {
		writeErr(w, 400, errors.New("backup name is required"))
		return
	}
	if err := a.RestoreBackup(req.Name); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (a *App) hCloudInit(w http.ResponseWriter, r *http.Request) {
	if err := a.InitCloud(); err != nil {
		writeErr(w, 409, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true})
}

func (a *App) hCloudTest(w http.ResponseWriter, r *http.Request) {
	cfg := a.Config()
	cloud, err := newCloud(cfg)
	if err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": "Cloud storage is not configured yet."})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := cloud.Ping(ctx); err != nil {
		writeJSON(w, 200, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	used, total, _ := cloud.About(ctx)
	m, err := cloud.GetManifest(ctx)
	resp := map[string]any{"ok": true, "used": used, "total": total, "remote": cloud.Describe()}
	if err == nil {
		resp["version"] = m.Version
	} else if errors.Is(err, ErrNoManifest) {
		resp["version"] = 0
	}
	writeJSON(w, 200, resp)
}

func (a *App) hConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, map[string]any{
			"config":   a.Config(),
			"paths":    a.Status().Paths,
			"rcloneOk": a.Config().RcloneExe != "",
			"exeDir":   a.exeDir,
			"defaults": DefaultConfig(a.exeDir),
		})
	case http.MethodPost:
		var nc Config
		if err := decodeBody(r, &nc); err != nil {
			writeErr(w, 400, err)
			return
		}
		if err := a.UpdateConfig(&nc); err != nil {
			writeErr(w, 400, err)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
	default:
		w.WriteHeader(405)
	}
}

func (a *App) hPick(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind  string `json:"kind"`
		Title string `json:"title"`
	}
	_ = decodeBody(r, &req)
	p, err := pickPath(req.Kind, req.Title)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"path": p})
}

func (a *App) hOpen(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path   string `json:"path"`
		Select bool   `json:"select"`
	}
	if err := decodeBody(r, &req); err != nil || req.Path == "" {
		writeErr(w, 400, errors.New("path is required"))
		return
	}
	if _, err := os.Stat(req.Path); err != nil {
		writeErr(w, 400, fmt.Errorf("path not found: %s", req.Path))
		return
	}
	if err := openInFileManager(req.Path, req.Select); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) hRcloneConfig(w http.ResponseWriter, r *http.Request) {
	cfg := a.Config()
	if cfg.RcloneExe == "" || !fileExists(cfg.RcloneExe) {
		writeErr(w, 400, errors.New("rclone was not found — install it or set its path in Settings"))
		return
	}

	// Write a small script and launch it in its own console. Passing the path
	// straight to `cmd /c start ...` used to mangle paths with spaces.
	script, content := rcloneSetupScript(a.dataDir, cfg.RcloneExe)
	if err := os.WriteFile(script, content, 0o755); err != nil {
		writeErr(w, 500, err)
		return
	}

	cmd, err := startRcloneSetup(script)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	cmd.Dir = filepath.Dir(cfg.RcloneExe)
	if err := cmd.Start(); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) hQuit(w http.ResponseWriter, r *http.Request) {
	if a.srv.Running() {
		writeErr(w, 409, errors.New("stop the server before closing TerrariaSync"))
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
	go func() {
		time.Sleep(300 * time.Millisecond)
		a.logs.Add("info", "TerrariaSync closed.")
		a.logs.Close()
		os.Exit(0)
	}()
}

func cleanPath(p string) string {
	return filepath.Clean(strings.TrimSpace(p))
}
