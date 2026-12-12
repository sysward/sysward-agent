package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/blakesmith/ar"
)

type debPackage struct {
	file    string // base name
	control string // the control file, without the trailing blank lines
	name    string
	version string
	arch    string
	size    int64
	sha256  string
}

// aptTime is the date format of a Release file. The time is always UTC.
const aptTime = "Mon, 02 Jan 2006 15:04:05 UTC"

// A control file is small. Anything larger is not a package we made.
const maxControl = 1 << 20

func readDeb(path string) (debPackage, error) {
	p := debPackage{file: filepath.Base(path)}
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	r := ar.NewReader(f)
	for {
		h, err := r.Next()
		if err == io.EOF {
			return p, fmt.Errorf("%s: no control archive", p.file)
		}
		if err != nil {
			return p, fmt.Errorf("%s: %w", p.file, err)
		}
		name := strings.TrimSuffix(strings.TrimSpace(h.Name), "/")
		if !strings.HasPrefix(name, "control.tar") {
			continue
		}
		var body io.Reader = r
		switch name {
		case "control.tar":
		case "control.tar.gz":
			zr, err := gzip.NewReader(r)
			if err != nil {
				return p, fmt.Errorf("%s: %w", p.file, err)
			}
			body = zr
		default:
			return p, fmt.Errorf("%s: %s is not supported, build the package with gzip for its control archive", p.file, name)
		}
		tr := tar.NewReader(body)
		for {
			th, err := tr.Next()
			if err == io.EOF {
				return p, fmt.Errorf("%s: no control file", p.file)
			}
			if err != nil {
				return p, fmt.Errorf("%s: %w", p.file, err)
			}
			if strings.TrimPrefix(th.Name, "./") != "control" {
				continue
			}
			raw, err := io.ReadAll(io.LimitReader(tr, maxControl+1))
			if err != nil {
				return p, fmt.Errorf("%s: %w", p.file, err)
			}
			if len(raw) > maxControl {
				return p, fmt.Errorf("%s: the control file is too large", p.file)
			}
			p.control = strings.TrimRight(string(raw), "\n")
			if strings.Contains(p.control, "\n\n") {
				return p, fmt.Errorf("%s: the control file has more than one paragraph", p.file)
			}
			p.name, p.version, p.arch = controlField(p.control, "Package"), controlField(p.control, "Version"), controlField(p.control, "Architecture")
			if !plainName(p.name) || p.version == "" || !plainName(p.arch) {
				return p, fmt.Errorf("%s: the control file needs Package, Version and Architecture", p.file)
			}
			if p.sha256, p.size, err = sumFile(path); err != nil {
				return p, err
			}
			return p, nil
		}
	}
}

func controlField(control, name string) string {
	for _, line := range strings.Split(control, "\n") {
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(k, name) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// plainName keeps a package or architecture name usable as a path element.
func plainName(s string) bool {
	if s == "" || s[0] == '.' || s[0] == '-' {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '+' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func buildApt(paths []string, out string, s *signer, now time.Time, validFor time.Duration) error {
	byArch := map[string][]debPackage{}
	var forAll []debPackage
	for _, path := range paths {
		p, err := readDeb(path)
		if err != nil {
			return err
		}
		if !plainName(p.file) {
			return fmt.Errorf("%s: the file name has characters a repository path cannot carry", p.file)
		}
		if err := copyFile(path, filepath.Join(out, poolPath(p))); err != nil {
			return err
		}
		if p.arch == "all" {
			forAll = append(forAll, p)
		} else {
			byArch[p.arch] = append(byArch[p.arch], p)
		}
	}
	if len(byArch) == 0 {
		byArch["all"] = nil
	}
	var archs []string
	for arch := range byArch {
		archs = append(archs, arch)
	}
	sort.Strings(archs)

	dist := filepath.Join(out, "dists", aptSuite)
	var sums strings.Builder
	for _, arch := range archs {
		pkgs := append(append([]debPackage{}, byArch[arch]...), forAll...)
		sort.Slice(pkgs, func(i, j int) bool {
			if pkgs[i].name != pkgs[j].name {
				return pkgs[i].name < pkgs[j].name
			}
			return pkgs[i].file < pkgs[j].file
		})
		var index bytes.Buffer
		for _, p := range pkgs {
			fmt.Fprintf(&index, "%s\nFilename: %s\nSize: %d\nSHA256: %s\n\n", p.control, poolPath(p), p.size, p.sha256)
		}
		packed, err := gz(index.Bytes())
		if err != nil {
			return err
		}
		rel := aptComponent + "/binary-" + arch + "/Packages"
		for name, data := range map[string][]byte{rel: index.Bytes(), rel + ".gz": packed} {
			if err := writeFile(filepath.Join(dist, name), data); err != nil {
				return err
			}
		}
		// Release lists the files in a fixed order.
		fmt.Fprintf(&sums, " %s %d %s\n", sum(index.Bytes()), index.Len(), rel)
		fmt.Fprintf(&sums, " %s %d %s\n", sum(packed), len(packed), rel+".gz")
	}
	// Valid-Until is inside the signed Release file. Past it, apt refuses the
	// repository, so a mirror cannot keep serving an old snapshot forever.
	release := fmt.Sprintf("Origin: SysWard\nLabel: SysWard\nSuite: %s\nCodename: %s\nDate: %s\nValid-Until: %s\nArchitectures: %s\nComponents: %s\nDescription: SysWard agent packages\nSHA256:\n%s",
		aptSuite, aptSuite, now.Format(aptTime), now.Add(validFor).Format(aptTime), strings.Join(archs, " "), aptComponent, sums.String())
	if err := writeFile(filepath.Join(dist, "Release"), []byte(release)); err != nil {
		return err
	}
	if s == nil {
		return nil
	}
	inline, err := s.clearSign([]byte(release))
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dist, "InRelease"), inline); err != nil {
		return err
	}
	detached, err := s.detachSign([]byte(release))
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(dist, "Release.gpg"), detached)
}

func poolPath(p debPackage) string {
	return "pool/" + aptComponent + "/" + p.name[:1] + "/" + p.name + "/" + p.file
}
