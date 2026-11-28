package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	ansiRe     = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07|\x1b[()][A-Z0-9]|\x1b[=>]`)
	buildRe    = regexp.MustCompile(`Terraria Server v([0-9][0-9.]*)`)
	progressRe = regexp.MustCompile(`^(.*?)[:\s]+(\d{1,3})%$`)
	joinedRe   = regexp.MustCompile(`(?i)^(.+?) has joined\.?$`)
	leftRe     = regexp.MustCompile(`(?i)^(.+?) has (?:left|disconnected)\.?$`)
)

// consoleProc is a running server attached to a pseudo-console: ConPTY on
// Windows, a pty on Linux/macOS.
type consoleProc interface {
	io.ReadWriteCloser
	Pid() int
	Wait(ctx context.Context) (uint32, error)
}

type serverSession struct {
	console   consoleProc
	pid       int
	startedAt time.Time

	readyCh   chan struct{}
	readyOnce sync.Once
	exitedCh  chan struct{}
	exitOnce  sync.Once

	saveWaiters []chan struct{}

	build     string
	exitCode  uint32
	exitErr   error
	lastCmd   string
	lastCmdAt time.Time
}

type Server struct {
	mu       sync.Mutex
	sess     *serverSession
	players  map[string]time.Time
	stopping bool
	logs     *LogStore
	onExit   func(code uint32, err error)
}

func NewServer(logs *LogStore) *Server {
	return &Server{logs: logs, players: map[string]time.Time{}}
}

func (s *Server) SetOnExit(fn func(code uint32, err error)) {
	s.mu.Lock()
	s.onExit = fn
	s.mu.Unlock()
}

func (s *Server) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sess != nil
}

func (s *Server) PID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == nil {
		return 0
	}
	return s.sess.pid
}

func (s *Server) Uptime() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == nil {
		return 0
	}
	return time.Since(s.sess.startedAt)
}

func (s *Server) Build() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess == nil {
		return ""
	}
	return s.sess.build
}

func (s *Server) Players() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.players))
	for name := range s.players {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (s *Server) Start(ctx context.Context, cfg *Config, generatedCfg string) error {
	s.mu.Lock()
	if s.sess != nil {
		s.mu.Unlock()
		return errors.New("server is already running")
	}
	s.players = map[string]time.Time{}
	s.stopping = false
	s.mu.Unlock()

	console, err := startConsole(cfg, generatedCfg, s.logs.Infof)
	if err != nil {
		return err
	}

	sess := &serverSession{
		console:   console,
		pid:       console.Pid(),
		startedAt: time.Now(),
		readyCh:   make(chan struct{}),
		exitedCh:  make(chan struct{}),
	}

	s.mu.Lock()
	s.sess = sess
	s.mu.Unlock()

	go s.readLoop(sess)
	go s.waitLoop(sess)

	select {
	case <-sess.readyCh:
		s.logs.Infof("Server is up (PID %d)", sess.pid)
		return nil
	case <-sess.exitedCh:
		return fmt.Errorf("server exited during startup (code %d)", sess.exitCode)
	case <-time.After(180 * time.Second):
		killTree(sess.pid)
		return errors.New("timed out waiting for the server to start")
	case <-ctx.Done():
		killTree(sess.pid)
		return ctx.Err()
	}
}

func (s *Server) Send(cmd string) error {
	s.mu.Lock()
	sess := s.sess
	if sess == nil {
		s.mu.Unlock()
		return errors.New("server is not running")
	}
	sess.lastCmd = cmd
	sess.lastCmdAt = time.Now()
	s.mu.Unlock()
	_, err := io.WriteString(sess.console, cmd+consoleNewline)
	return err
}

// SaveNow asks the server to save and waits until the save has been written.
func (s *Server) SaveNow(ctx context.Context, timeout time.Duration) error {
	s.mu.Lock()
	sess := s.sess
	if sess == nil {
		s.mu.Unlock()
		return errors.New("server is not running")
	}
	ch := make(chan struct{})
	sess.saveWaiters = append(sess.saveWaiters, ch)
	sess.lastCmd = "save"
	sess.lastCmdAt = time.Now()
	s.mu.Unlock()

	if _, err := io.WriteString(sess.console, "save"+consoleNewline); err != nil {
		return err
	}
	select {
	case <-ch:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("the server did not confirm the save within %s", timeout)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Stop saves the world, exits the server and waits for the process to die.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	sess := s.sess
	if sess == nil {
		s.mu.Unlock()
		return nil
	}
	s.stopping = true
	s.mu.Unlock()

	s.logs.Add("info", "Asking the server to save the worldâ€¦")
	if err := s.SaveNow(ctx, 180*time.Second); err != nil {
		s.logs.Warnf("%v â€” asking the server to exit anyway.", err)
	} else {
		s.logs.Add("success", "World saved.")
	}

	s.logs.Add("info", "Shutting down the serverâ€¦")
	_ = s.Send("exit")

	select {
	case <-sess.exitedCh:
	case <-time.After(90 * time.Second):
		s.logs.Warnf("Server did not exit within 90s; terminating process %d.", sess.pid)
		killTree(sess.pid)
		select {
		case <-sess.exitedCh:
		case <-time.After(20 * time.Second):
		}
	}
	return nil
}

func (s *Server) readLoop(sess *serverSession) {
	buf := make([]byte, 8192)
	var carry string
	for {
		n, err := sess.console.Read(buf)
		if n > 0 {
			carry += string(buf[:n])
			carry = ansiRe.ReplaceAllString(carry, "")
			for {
				i := strings.IndexAny(carry, "\r\n")
				if i < 0 {
					break
				}
				line := carry[:i]
				carry = carry[i+1:]
				s.handleLine(sess, line)
			}
			if len(carry) > 4096 {
				s.handleLine(sess, carry)
				carry = ""
			}
		}
		if err != nil {
			return
		}
	}
}

func (s *Server) handleLine(sess *serverSession, raw string) {
	line := strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, raw))
	if line == "" || line == ":" {
		return
	}
	// Terraria prefixes the prompt to whatever gets echoed next.
	line = strings.TrimSpace(strings.TrimPrefix(line, ":"))
	if line == "" {
		return
	}

	s.mu.Lock()
	isEcho := line == sess.lastCmd && time.Since(sess.lastCmdAt) < 6*time.Second
	if isEcho {
		sess.lastCmd = ""
	}
	s.mu.Unlock()
	if isEcho {
		return
	}

	if m := buildRe.FindStringSubmatch(line); m != nil {
		s.mu.Lock()
		sess.build = m[1]
		s.mu.Unlock()
	}

	if m := progressRe.FindStringSubmatch(line); m != nil {
		pct, _ := strconv.Atoi(m[2])
		s.logs.Progress(strings.TrimSpace(m[1]), pct)
		return
	}

	low := strings.ToLower(line)

	if strings.Contains(low, "listening on port") {
		sess.readyOnce.Do(func() { close(sess.readyCh) })
		s.logs.Add("success", line)
		return
	}
	if strings.Contains(low, "backing up world file") {
		s.mu.Lock()
		waiters := sess.saveWaiters
		sess.saveWaiters = nil
		s.mu.Unlock()
		for _, ch := range waiters {
			close(ch)
		}
		s.logs.Add("info", line)
		return
	}
	if m := joinedRe.FindStringSubmatch(line); m != nil {
		name := strings.TrimSpace(m[1])
		s.mu.Lock()
		s.players[name] = time.Now()
		s.mu.Unlock()
		s.logs.Add("player", name+" joined")
		return
	}
	if m := leftRe.FindStringSubmatch(line); m != nil {
		name := strings.TrimSpace(m[1])
		s.mu.Lock()
		delete(s.players, name)
		s.mu.Unlock()
		s.logs.Add("player", name+" left")
		return
	}

	switch {
	case strings.Contains(low, "exception") || strings.Contains(low, "failed") ||
		(strings.Contains(low, "error") && !strings.Contains(low, "error logging enabled")):
		s.logs.Add("warn", line)
	case strings.Contains(low, "saving before exit"):
		s.logs.Add("info", line)
	default:
		s.logs.Add("server", line)
	}
}

func (s *Server) waitLoop(sess *serverSession) {
	code, err := sess.console.Wait(context.Background())
	sess.exitCode = code
	sess.exitErr = err

	s.mu.Lock()
	stopping := s.stopping
	if s.sess == sess {
		s.sess = nil
	}
	onExit := s.onExit
	s.mu.Unlock()

	sess.exitOnce.Do(func() { close(sess.exitedCh) })
	_ = sess.console.Close()

	if stopping {
		s.logs.Infof("Server stopped (exit code %d).", code)
	} else if err != nil {
		s.logs.Errorf("Server exited unexpectedly: %v", err)
	} else {
		s.logs.Warnf("Server exited unexpectedly (code %d).", code)
	}
	if onExit != nil {
		onExit(code, err)
	}
}

// writeServerConfig generates the config file the server is launched with.
func writeServerConfig(path string, cfg *Config) error {
	var b strings.Builder
	fmt.Fprintf(&b, "world=%s\n", cfg.serverPath(cfg.WorldPath()))
	fmt.Fprintf(&b, "worldpath=%s\n", cfg.serverPath(cfg.WorldDir))
	fmt.Fprintf(&b, "port=%d\n", cfg.PortOrDefault())
	fmt.Fprintf(&b, "maxplayers=%d\n", cfg.MaxPlayersOrDefault())
	fmt.Fprintf(&b, "password=%s\n", cfg.Password)
	fmt.Fprintf(&b, "motd=%s\n", cfg.Motd)
	fmt.Fprintf(&b, "autosave=%d\n", cfg.AutosaveOrDefault())
	fmt.Fprintf(&b, "secure=0\n")
	fmt.Fprintf(&b, "upnp=0\n")
	fmt.Fprintf(&b, "npcstream=60\n")
	fmt.Fprintf(&b, "priority=1\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}
