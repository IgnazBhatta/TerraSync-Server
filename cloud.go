package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ErrNoManifest    = errors.New("cloud manifest not found")
	ErrNotConfigured = errors.New("cloud storage is not configured")
)

// TransferStats is one progress sample from the rclone backend.
type TransferStats struct {
	Direction string // "upload" or "download"
	Bytes     int64  // transferred so far
	Total     int64  // total bytes for this operation
	Speed     float64
	ETA       int // seconds left, -1 when unknown
	Done      bool
}

// transferHook is installed by the App so the web UI can show a progress bar.
// There is only ever one App in the process.
var transferHook func(TransferStats)

func reportTransfer(st TransferStats) {
	if transferHook != nil {
		transferHook(st)
	}
}

type CloudStore interface {
	Kind() string
	Describe() string
	Ping(ctx context.Context) error
	About(ctx context.Context) (used, total int64, err error)
	GetManifest(ctx context.Context) (*Manifest, error)
	PutManifest(ctx context.Context, m *Manifest) error
	DownloadFiles(ctx context.Context, destDir string, files []FileRef) error
	UploadFiles(ctx context.Context, srcDir string, files []FileRef) error
	VerifyFile(ctx context.Context, rel string, ref FileRef) error
	UploadDir(ctx context.Context, localDir, rel string) error
	DownloadDir(ctx context.Context, rel, destDir string) error
	ListDirs(ctx context.Context, rel string) ([]string, error)
	DeleteFile(ctx context.Context, rel string) error
	PutText(ctx context.Context, rel, text string) error
	GetText(ctx context.Context, rel string) (string, error)
}

func newCloud(c *Config) (CloudStore, error) {
	switch c.CloudBackend {
	case "local":
		if c.LocalCloudDir == "" {
			return nil, ErrNotConfigured
		}
		return &localStore{root: c.LocalCloudDir}, nil
	case "", "rclone":
		if c.RcloneExe == "" || c.RcloneRemote == "" || !strings.Contains(c.RcloneRemote, ":") {
			return nil, ErrNotConfigured
		}
		return &rcloneStore{exe: c.RcloneExe, remote: strings.TrimSuffix(c.RcloneRemote, "/")}, nil
	default:
		return nil, fmt.Errorf("unknown cloud backend %q", c.CloudBackend)
	}
}

// ---------------------------------------------------------------- rclone

type rcloneStore struct {
	exe    string
	remote string
}

func (r *rcloneStore) Kind() string     { return "rclone" }
func (r *rcloneStore) Describe() string { return r.remote }

func (r *rcloneStore) path(rel string) string {
	rel = strings.TrimPrefix(rel, "/")
	if rel == "" {
		return r.remote
	}
	return r.remote + "/" + rel
}

func (r *rcloneStore) run(ctx context.Context, timeout time.Duration, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	base := []string{
		"--stats", "0",
		"--retries", "3",
		"--low-level-retries", "5",
		"--contimeout", "30s",
		"--timeout", "10m",
	}
	cmd := exec.CommandContext(ctx, r.exe, append(base, args...)...)
	cmd.SysProcAttr = hiddenSysProcAttr()
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), errb.String(), fmt.Errorf("rclone timed out after %s", timeout)
	}
	return out.String(), errb.String(), err
}

// runTransfer runs a copy operation and turns rclone's periodic stats lines
// into progress updates for the UI. Errors keep rclone's normal text format so
// the existing error handling still applies.
func (r *rcloneStore) runTransfer(ctx context.Context, timeout time.Duration, direction string, args ...string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	base := []string{
		"--stats", "500ms",
		"--stats-one-line",
		"--stats-log-level", "NOTICE",
		"--retries", "3",
		"--low-level-retries", "5",
		"--contimeout", "30s",
		"--timeout", "10m",
	}
	cmd := exec.CommandContext(ctx, r.exe, append(base, args...)...)
	cmd.SysProcAttr = hiddenSysProcAttr()
	var out bytes.Buffer
	lw := &lineWriter{direction: direction}
	cmd.Stdout = &out
	cmd.Stderr = lw
	err := cmd.Run()
	stderr := lw.String()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), stderr, fmt.Errorf("rclone timed out after %s", timeout)
	}
	return out.String(), stderr, err
}

// lineWriter buffers rclone's stderr, forwards stats lines to the progress hook
// and keeps the full text for error messages.
type lineWriter struct {
	mu        sync.Mutex
	buf       []byte
	all       strings.Builder
	direction string
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.all.Write(p)
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexAny(w.buf, "\r\n")
		if i < 0 {
			break
		}
		line := string(w.buf[:i])
		w.buf = w.buf[i+1:]
		if st, ok := parseRcloneStatsLine(line); ok {
			st.Direction = w.direction
			reportTransfer(st)
		}
	}
	return len(p), nil
}

func (w *lineWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.all.String()
}

// parseRcloneStatsLine understands lines such as
//
//	2026/11/28 10:43:44 NOTICE:    5.234 MiB / 11.046 MiB, 47%, 1.234 MiB/s, ETA 5s
func parseRcloneStatsLine(line string) (TransferStats, bool) {
	i := strings.Index(line, "NOTICE:")
	if i < 0 {
		return TransferStats{}, false
	}
	rest := strings.TrimSpace(line[i+len("NOTICE:"):])
	parts := strings.Split(rest, ",")
	if len(parts) < 4 {
		return TransferStats{}, false
	}
	ab := strings.Split(parts[0], "/")
	if len(ab) != 2 {
		return TransferStats{}, false
	}
	cur, ok1 := parseSizeToken(ab[0])
	total, ok2 := parseSizeToken(ab[1])
	if !ok1 || !ok2 {
		return TransferStats{}, false
	}
	pct := strings.TrimSuffix(strings.TrimSpace(parts[1]), "%")
	if _, err := strconv.ParseFloat(pct, 64); err != nil {
		return TransferStats{}, false
	}
	speed, _ := parseSizeToken(strings.TrimSuffix(strings.TrimSpace(parts[2]), "/s"))
	eta := -1
	etaText := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(parts[3]), "ETA"))
	if f := strings.Fields(etaText); len(f) > 0 && f[0] != "-" {
		if d, err := time.ParseDuration(f[0]); err == nil {
			eta = int(d.Seconds())
		}
	}
	return TransferStats{Bytes: cur, Total: total, Speed: float64(speed), ETA: eta}, true
}

// parseSizeToken parses rclone's "11.046 MiB" style sizes.
func parseSizeToken(s string) (int64, bool) {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) != 2 {
		return 0, false
	}
	n, err := strconv.ParseFloat(f[0], 64)
	if err != nil {
		return 0, false
	}
	mult := map[string]float64{
		"b": 1, "bytes": 1, "byte": 1,
		"kib": 1 << 10, "kb": 1e3,
		"mib": 1 << 20, "mb": 1e6,
		"gib": 1 << 30, "gb": 1e9,
		"tib": 1 << 40, "tb": 1e12,
		"pib": 1 << 50, "pb": 1e15,
	}[strings.ToLower(f[1])]
	if mult == 0 {
		return 0, false
	}
	return int64(n * mult), true
}

func (r *rcloneStore) Ping(ctx context.Context) error {
	_, stderr, err := r.run(ctx, 2*time.Minute, "mkdir", r.path(""))
	if err != nil {
		return fmt.Errorf("rclone: %s", cleanRcloneErr(stderr, err))
	}
	_, stderr, err = r.run(ctx, 2*time.Minute, "lsf", "--max-depth", "1", r.path(""))
	if err != nil {
		return fmt.Errorf("rclone: %s", cleanRcloneErr(stderr, err))
	}
	return nil
}

func (r *rcloneStore) About(ctx context.Context) (int64, int64, error) {
	backend := r.remote
	if i := strings.Index(backend, ":"); i >= 0 {
		backend = backend[:i+1]
	}
	out, stderr, err := r.run(ctx, 90*time.Second, "about", backend, "--json")
	if err != nil {
		return 0, 0, fmt.Errorf("rclone about: %s", cleanRcloneErr(stderr, err))
	}
	var a struct {
		Total int64 `json:"total"`
		Used  int64 `json:"used"`
		Free  int64 `json:"free"`
	}
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		return 0, 0, nil
	}
	return a.Used, a.Total, nil
}

func (r *rcloneStore) GetManifest(ctx context.Context) (*Manifest, error) {
	out, stderr, err := r.run(ctx, 2*time.Minute, "cat", r.path("manifest.json"))
	if err != nil {
		if isRcloneNotConfigured(stderr) {
			return nil, errRemoteNotSetUp
		}
		if isNotFound(stderr) {
			return nil, ErrNoManifest
		}
		return nil, fmt.Errorf("reading manifest: %s", cleanRcloneErr(stderr, err))
	}
	var m Manifest
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		return nil, fmt.Errorf("manifest is corrupt: %w", err)
	}
	return &m, nil
}

func (r *rcloneStore) PutManifest(ctx context.Context, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp("", "terrasync-manifest-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	_, stderr, err := r.run(ctx, 2*time.Minute, "copyto", tmpName, r.path("manifest.json"))
	if err != nil {
		return fmt.Errorf("writing manifest: %s", cleanRcloneErr(stderr, err))
	}
	return nil
}

func (r *rcloneStore) DownloadFiles(ctx context.Context, destDir string, files []FileRef) error {
	total := filesTotal(files)
	reportTransfer(TransferStats{Direction: "download", Total: total})
	for _, f := range files {
		if _, stderr, err := r.runTransfer(ctx, 20*time.Minute, "download",
			"copyto", r.path("current/"+f.Name), filepath.Join(destDir, f.Name)); err != nil {
			return fmt.Errorf("downloading %s: %s", f.Name, cleanRcloneErr(stderr, err))
		}
	}
	reportTransfer(TransferStats{Direction: "download", Bytes: total, Total: total, Done: true})
	return nil
}

func (r *rcloneStore) UploadFiles(ctx context.Context, srcDir string, files []FileRef) error {
	total := filesTotal(files)
	reportTransfer(TransferStats{Direction: "upload", Total: total})
	for _, f := range files {
		if _, stderr, err := r.runTransfer(ctx, 20*time.Minute, "upload",
			"copyto", filepath.Join(srcDir, f.Name), r.path("current/"+f.Name)); err != nil {
			return fmt.Errorf("uploading %s: %s", f.Name, cleanRcloneErr(stderr, err))
		}
	}
	reportTransfer(TransferStats{Direction: "upload", Bytes: total, Total: total, Done: true})
	return nil
}

func (r *rcloneStore) VerifyFile(ctx context.Context, rel string, ref FileRef) error {
	out, stderr, err := r.run(ctx, 2*time.Minute, "lsjson", "--stat", "--hash", r.path(rel))
	if err != nil {
		return fmt.Errorf("verifying %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	var info struct {
		Size   int64             `json:"Size"`
		Hashes map[string]string `json:"Hashes"`
	}
	if err := json.Unmarshal([]byte(out), &info); err != nil {
		return fmt.Errorf("verifying %s: %w", rel, err)
	}
	if info.Size != ref.Size {
		return fmt.Errorf("verifying %s: size mismatch (cloud %d, local %d)", rel, info.Size, ref.Size)
	}
	if md5hex, ok := info.Hashes["md5"]; ok && md5hex != "" && !strings.EqualFold(md5hex, ref.MD5) {
		return fmt.Errorf("verifying %s: checksum mismatch", rel)
	}
	return nil
}

func (r *rcloneStore) UploadDir(ctx context.Context, localDir, rel string) error {
	total := dirSize(localDir)
	reportTransfer(TransferStats{Direction: "upload", Total: total})
	_, stderr, err := r.runTransfer(ctx, 30*time.Minute, "upload", "copy", localDir, r.path(rel))
	if err != nil {
		return fmt.Errorf("uploading %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	reportTransfer(TransferStats{Direction: "upload", Bytes: total, Total: total, Done: true})
	return nil
}

func (r *rcloneStore) DownloadDir(ctx context.Context, rel, destDir string) error {
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	reportTransfer(TransferStats{Direction: "download"})
	_, stderr, err := r.runTransfer(ctx, 30*time.Minute, "download", "copy", r.path(rel), destDir)
	if err != nil {
		return fmt.Errorf("downloading %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	reportTransfer(TransferStats{Direction: "download", Done: true})
	return nil
}

func (r *rcloneStore) ListDirs(ctx context.Context, rel string) ([]string, error) {
	out, stderr, err := r.run(ctx, 2*time.Minute, "lsf", "--dirs-only", r.path(rel))
	if err != nil {
		if isRcloneNotConfigured(stderr) {
			return nil, errRemoteNotSetUp
		}
		if isNotFound(stderr) {
			return nil, nil
		}
		return nil, fmt.Errorf("listing %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	var dirs []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimSuffix(line, "/")
		if line != "" {
			dirs = append(dirs, line)
		}
	}
	return dirs, nil
}

func (r *rcloneStore) DeleteFile(ctx context.Context, rel string) error {
	_, stderr, err := r.run(ctx, 2*time.Minute, "deletefile", r.path(rel))
	if err != nil && !isNotFound(stderr) {
		return fmt.Errorf("deleting %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	return nil
}

func (r *rcloneStore) PutText(ctx context.Context, rel, text string) error {
	tmp, err := os.CreateTemp("", "terrasync-*.txt")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.WriteString(text); err != nil {
		tmp.Close()
		return err
	}
	tmp.Close()
	_, stderr, err := r.run(ctx, 2*time.Minute, "copyto", name, r.path(rel))
	if err != nil {
		return fmt.Errorf("writing %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	return nil
}

func (r *rcloneStore) GetText(ctx context.Context, rel string) (string, error) {
	out, stderr, err := r.run(ctx, 2*time.Minute, "cat", r.path(rel))
	if err != nil {
		if isRcloneNotConfigured(stderr) {
			return "", errRemoteNotSetUp
		}
		if isNotFound(stderr) {
			return "", os.ErrNotExist
		}
		return "", fmt.Errorf("reading %s: %s", rel, cleanRcloneErr(stderr, err))
	}
	return out, nil
}

// stripNotices drops rclone's NOTICE lines: they can contain "not found"
// (e.g. "Config file ... not found - using defaults") and would otherwise make
// a missing remote look like a missing file.
func stripNotices(stderr string) string {
	var b strings.Builder
	for _, line := range strings.Split(stderr, "\n") {
		if strings.Contains(strings.ToUpper(line), "NOTICE:") {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func isNotFound(stderr string) bool {
	// These phrases only ever mean "that file/folder is missing". Check them on
	// the raw text: rclone reports a missing manifest as a NOTICE
	// ("NOTICE: Failed to cat: directory not found"), and stripNotices below
	// would throw the whole message away.
	low := strings.ToLower(stderr)
	for _, s := range []string{
		"directory not found", "object not found", "error 404",
		"doesn't exist", "does not exist", "no such file",
	} {
		if strings.Contains(low, s) {
			return true
		}
	}
	// A generic "not found" is only trusted outside rclone's startup NOTICEs,
	// because "Config file ... not found" means the remote is missing, not the file.
	s := strings.ToLower(stripNotices(stderr))
	if strings.Contains(s, "config file") || strings.Contains(s, "section in config") {
		return false
	}
	return strings.Contains(s, "not found")
}

const remoteNotSetUpMsg = "the rclone remote is not set up yet — open Settings and click “Set up Google Drive (rclone)”"

var errRemoteNotSetUp = errors.New(remoteNotSetUpMsg)

// isRcloneNotConfigured reports a missing rclone remote/config, as opposed to
// a missing file in a working remote.
func isRcloneNotConfigured(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "didn't find section in config file") ||
		strings.Contains(low, "couldn't find section in config file") ||
		strings.Contains(low, "no such remote") ||
		(strings.Contains(low, "config file") && strings.Contains(low, "not found"))
}

func cleanRcloneErr(stderr string, err error) string {
	if isRcloneNotConfigured(stderr) {
		return remoteNotSetUpMsg
	}
	s := strings.TrimSpace(stderr)
	low := strings.ToLower(s)
	switch {
	case strings.Contains(low, "no such host"), strings.Contains(low, "connection refused"),
		strings.Contains(low, "network is unreachable"), strings.Contains(low, "timeout"):
		return "could not reach the cloud — check your internet connection"
	}
	if s == "" {
		return err.Error()
	}
	lines := strings.Split(s, "\n")
	// rclone puts the useful message last.
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l == "" || strings.HasPrefix(l, "NOTICE:") || strings.HasPrefix(l, "NOTICE") {
			continue
		}
		return l
	}
	return s
}

// ---------------------------------------------------------------- local folder

type localStore struct {
	root string
}

func (l *localStore) Kind() string     { return "local" }
func (l *localStore) Describe() string { return l.root }

func (l *localStore) path(rel string) string {
	rel = strings.TrimPrefix(rel, "/")
	return filepath.Join(l.root, filepath.FromSlash(rel))
}

func (l *localStore) Ping(ctx context.Context) error {
	return os.MkdirAll(l.root, 0o755)
}

func (l *localStore) About(ctx context.Context) (int64, int64, error) {
	return 0, 0, nil
}

func (l *localStore) GetManifest(ctx context.Context) (*Manifest, error) {
	b, err := os.ReadFile(l.path("manifest.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNoManifest
		}
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest is corrupt: %w", err)
	}
	return &m, nil
}

func (l *localStore) PutManifest(ctx context.Context, m *Manifest) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	p := l.path("manifest.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(p, b)
}

func (l *localStore) DownloadFiles(ctx context.Context, destDir string, files []FileRef) error {
	for _, f := range files {
		if err := copyFile(l.path("current/"+f.Name), filepath.Join(destDir, f.Name)); err != nil {
			return fmt.Errorf("downloading %s: %w", f.Name, err)
		}
	}
	return nil
}

func (l *localStore) UploadFiles(ctx context.Context, srcDir string, files []FileRef) error {
	for _, f := range files {
		if err := copyFile(filepath.Join(srcDir, f.Name), l.path("current/"+f.Name)); err != nil {
			return fmt.Errorf("uploading %s: %w", f.Name, err)
		}
	}
	return nil
}

func (l *localStore) VerifyFile(ctx context.Context, rel string, ref FileRef) error {
	got, err := hashFile(l.path(rel))
	if err != nil {
		return fmt.Errorf("verifying %s: %w", rel, err)
	}
	if got.SHA256 != ref.SHA256 || got.Size != ref.Size {
		return fmt.Errorf("verifying %s: checksum mismatch", rel)
	}
	return nil
}

func (l *localStore) UploadDir(ctx context.Context, localDir, rel string) error {
	entries, err := os.ReadDir(localDir)
	if err != nil {
		return err
	}
	dst := l.path(rel)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := copyFile(filepath.Join(localDir, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (l *localStore) DownloadDir(ctx context.Context, rel, destDir string) error {
	entries, err := os.ReadDir(l.path(rel))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if err := copyFile(l.path(rel+"/"+e.Name()), filepath.Join(destDir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func (l *localStore) ListDirs(ctx context.Context, rel string) ([]string, error) {
	entries, err := os.ReadDir(l.path(rel))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	return dirs, nil
}

func (l *localStore) DeleteFile(ctx context.Context, rel string) error {
	err := os.Remove(l.path(rel))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l *localStore) PutText(ctx context.Context, rel, text string) error {
	p := l.path(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(p, []byte(text))
}

func (l *localStore) GetText(ctx context.Context, rel string) (string, error) {
	b, err := os.ReadFile(l.path(rel))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ---------------------------------------------------------------- helpers

func filesTotal(files []FileRef) int64 {
	var n int64
	for _, f := range files {
		n += f.Size
	}
	return n
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.Walk(dir, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n += info.Size()
		}
		return nil
	})
	return n
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func writeFileAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
