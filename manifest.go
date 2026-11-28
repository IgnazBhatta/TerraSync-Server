package main

import (
	"fmt"
	"sort"
	"time"
)

const manifestSchema = 1

type VersionEntry struct {
	Version int    `json:"version"`
	AtUTC   string `json:"atUtc"`
	By      string `json:"by"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Note    string `json:"note,omitempty"`
}

type BackupEntry struct {
	Name    string    `json:"name"`
	Version int       `json:"version"`
	AtUTC   string    `json:"atUtc"`
	By      string    `json:"by"`
	Kind    string    `json:"kind"` // auto | manual
	Label   string    `json:"label,omitempty"`
	Size    int64     `json:"size"`
	Files   []FileRef `json:"files"`
}

type Manifest struct {
	Schema       int            `json:"schema"`
	WorldID      string         `json:"worldId"`
	WorldName    string         `json:"worldName"`
	Version      int            `json:"version"`
	UpdatedAtUTC string         `json:"updatedAtUtc"`
	UpdatedBy    string         `json:"updatedBy"`
	ServerBuild  string         `json:"serverBuild"`
	Files        []FileRef      `json:"files"`
	History      []VersionEntry `json:"history"`
	Backups      []BackupEntry  `json:"backups"`
}

func (m *Manifest) Aggregate() string { return aggregateHash(m.Files) }

func (m *Manifest) File(name string) (FileRef, bool) {
	for _, f := range m.Files {
		if f.Name == name {
			return f, true
		}
	}
	return FileRef{}, false
}

func (m *Manifest) TotalSize() int64 {
	var n int64
	for _, f := range m.Files {
		n += f.Size
	}
	return n
}

// pushHistory appends an entry, keeping the newest 100.
func (m *Manifest) pushHistory(e VersionEntry) {
	m.History = append(m.History, e)
	if len(m.History) > 100 {
		m.History = m.History[len(m.History)-100:]
	}
}

// findBackup looks a backup up by folder name.
func (m *Manifest) findBackup(name string) (*BackupEntry, bool) {
	for i := range m.Backups {
		if m.Backups[i].Name == name {
			return &m.Backups[i], true
		}
	}
	return nil, false
}

func (m *Manifest) addBackup(b BackupEntry) {
	m.Backups = append(m.Backups, b)
	sort.Slice(m.Backups, func(i, j int) bool { return m.Backups[i].Name < m.Backups[j].Name })
}

func backupFolderName(version int, at time.Time, kind, label string) string {
	ts := at.UTC().Format("20060102T150405Z")
	switch kind {
	case "manual":
		l := sanitizeLabel(label)
		if l != "" {
			return fmt.Sprintf("manual_%s_%s", ts, l)
		}
		return "manual_" + ts
	default:
		return fmt.Sprintf("v%04d_%s", version, ts)
	}
}

func sanitizeLabel(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out = append(out, r)
		case r == '-' || r == '_':
			out = append(out, r)
		case r == ' ':
			out = append(out, '-')
		}
	}
	if len(out) > 32 {
		out = out[:32]
	}
	return string(out)
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }
