package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type result struct{ debs, rpms int }

// Fixed names inside the output directory.
const (
	aptSuite     = "stable"
	aptComponent = "main"
	keyArmored   = "sysward-agent-key.asc"
	keyBinary    = "sysward-agent-key.gpg"
)

func build(in, out string, s *signer, now time.Time, validFor time.Duration) (result, error) {
	var res result
	entries, err := os.ReadDir(in)
	if err != nil {
		return res, err
	}
	var debs, rpms []string
	for _, e := range entries {
		switch {
		case e.IsDir():
		case strings.HasSuffix(e.Name(), ".deb"):
			debs = append(debs, filepath.Join(in, e.Name()))
		case strings.HasSuffix(e.Name(), ".rpm"):
			rpms = append(rpms, filepath.Join(in, e.Name()))
		}
	}
	if len(debs)+len(rpms) == 0 {
		return res, fmt.Errorf("no .deb or .rpm packages in %s", in)
	}
	sort.Strings(debs)
	sort.Strings(rpms)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return res, err
	}
	// Only the two directories this tool owns are replaced.
	for _, dir := range []string{"apt", "yum"} {
		if err := os.RemoveAll(filepath.Join(out, dir)); err != nil {
			return res, err
		}
	}
	for _, name := range []string{keyArmored, keyBinary} {
		if err := os.Remove(filepath.Join(out, name)); err != nil && !os.IsNotExist(err) {
			return res, err
		}
	}
	if len(debs) > 0 {
		if err := buildApt(debs, filepath.Join(out, "apt"), s, now, validFor); err != nil {
			return res, fmt.Errorf("apt repository: %w", err)
		}
	}
	if len(rpms) > 0 {
		if err := buildYum(rpms, filepath.Join(out, "yum"), s, now); err != nil {
			return res, fmt.Errorf("yum repository: %w", err)
		}
	}
	if s != nil {
		armored, binary, err := s.publicKey()
		if err != nil {
			return res, err
		}
		if err := writeFile(filepath.Join(out, keyArmored), armored); err != nil {
			return res, err
		}
		if err := writeFile(filepath.Join(out, keyBinary), binary); err != nil {
			return res, err
		}
	}
	return result{debs: len(debs), rpms: len(rpms)}, nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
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
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func sum(data []byte) string {
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

func sumFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// gz compresses without a file name or a time in the header, so the same
// input gives the same bytes.
func gz(data []byte) ([]byte, error) {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
