package main

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// FileRef is one synced world file with its hashes.
type FileRef struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	MD5    string `json:"md5"`
}

// WorldFiles is the result of hashing the local (or downloaded) world.
type WorldFiles struct {
	Aggregate string
	Files     []FileRef
	TotalSize int64
}

func hashFile(path string) (FileRef, error) {
	f, err := os.Open(path)
	if err != nil {
		return FileRef{}, err
	}
	defer f.Close()
	sh := sha256.New()
	mh := md5.New()
	n, err := io.Copy(io.MultiWriter(sh, mh), f)
	if err != nil {
		return FileRef{}, err
	}
	return FileRef{
		Name:   fileBase(path),
		Size:   n,
		SHA256: hex.EncodeToString(sh.Sum(nil)),
		MD5:    hex.EncodeToString(mh.Sum(nil)),
	}, nil
}

func hashWorldFiles(paths []string) (*WorldFiles, error) {
	var out WorldFiles
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		ref, err := hashFile(p)
		if err != nil {
			return nil, fmt.Errorf("hashing %s: %w", p, err)
		}
		out.Files = append(out.Files, ref)
		out.TotalSize += ref.Size
	}
	if len(out.Files) == 0 {
		return nil, fmt.Errorf("no world files found")
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Name < out.Files[j].Name })
	out.Aggregate = aggregateHash(out.Files)
	return &out, nil
}

func aggregateHash(files []FileRef) string {
	cp := append([]FileRef(nil), files...)
	sort.Slice(cp, func(i, j int) bool { return cp[i].Name < cp[j].Name })
	var b strings.Builder
	for _, f := range cp {
		b.WriteString(f.Name)
		b.WriteByte('\t')
		b.WriteString(strings.ToLower(f.SHA256))
		b.WriteByte('\n')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func fileBase(p string) string {
	i := strings.LastIndexAny(p, `\/`)
	if i < 0 {
		return p
	}
	return p[i+1:]
}

func shortHash(h string) string {
	if len(h) <= 10 {
		return h
	}
	return h[:10]
}
