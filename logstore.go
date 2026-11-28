package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type LogLine struct {
	Seq   int64  `json:"seq"`
	At    string `json:"at"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// LogStore keeps a ring buffer of log lines for the web UI and mirrors them to a file.
type LogStore struct {
	mu    sync.Mutex
	lines []LogLine
	seq   int64
	file  *os.File
}

func NewLogStore(dataDir string) *LogStore {
	l := &LogStore{}
	logDir := filepath.Join(dataDir, "logs")
	_ = os.MkdirAll(logDir, 0o755)
	name := filepath.Join(logDir, "terrasync-"+time.Now().Format("20060102")+".log")
	f, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err == nil {
		if st, serr := f.Stat(); serr == nil && st.Size() == 0 {
			_, _ = f.WriteString("\ufeff")
		}
		l.file = f
	}
	return l
}

func (l *LogStore) Add(level, text string) {
	now := time.Now()
	line := LogLine{
		At:    now.UTC().Format(time.RFC3339),
		Level: level,
		Text:  text,
	}
	l.mu.Lock()
	l.seq++
	line.Seq = l.seq
	l.lines = append(l.lines, line)
	if len(l.lines) > 4000 {
		l.lines = l.lines[len(l.lines)-3000:]
	}
	if l.file != nil {
		fmt.Fprintf(l.file, "%s [%-7s] %s\n", now.Format("2006-01-02 15:04:05"), level, text)
	}
	l.mu.Unlock()
}

func (l *LogStore) Infof(format string, args ...any)  { l.Add("info", fmt.Sprintf(format, args...)) }
func (l *LogStore) Warnf(format string, args ...any)  { l.Add("warn", fmt.Sprintf(format, args...)) }
func (l *LogStore) Errorf(format string, args ...any) { l.Add("error", fmt.Sprintf(format, args...)) }

// Progress replaces the previous line when it is the same progress phase.
func (l *LogStore) Progress(phase string, pct int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	text := fmt.Sprintf("%s: %d%%", phase, pct)
	if n := len(l.lines); n > 0 && l.lines[n-1].Level == "progress" {
		last := l.lines[n-1].Text
		if len(last) > len(phase)+2 && last[:len(phase)] == phase {
			l.seq++
			l.lines[n-1].Seq = l.seq
			l.lines[n-1].Text = text
			l.lines[n-1].At = time.Now().UTC().Format(time.RFC3339)
			return
		}
	}
	l.seq++
	l.lines = append(l.lines, LogLine{
		Seq:   l.seq,
		At:    time.Now().UTC().Format(time.RFC3339),
		Level: "progress",
		Text:  text,
	})
	if l.file != nil {
		fmt.Fprintf(l.file, "%s [progress] %s\n", time.Now().Format("2006-01-02 15:04:05"), text)
	}
}

func (l *LogStore) Since(seq int64) ([]LogLine, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]LogLine, 0, 64)
	for _, ln := range l.lines {
		if ln.Seq > seq {
			out = append(out, ln)
		}
	}
	return out, l.seq
}

func (l *LogStore) Tail(n int) []LogLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n > len(l.lines) {
		n = len(l.lines)
	}
	out := make([]LogLine, n)
	copy(out, l.lines[len(l.lines)-n:])
	return out
}

func (l *LogStore) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		l.file.Close()
		l.file = nil
	}
}
