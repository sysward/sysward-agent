package main

import (
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cavaliergopher/rpm"
)

type rpmPackage struct {
	file   string
	sha256 string
	size   int64
	mtime  int64
	pkg    *rpm.Package
}

func esc(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func (p rpmPackage) versionTag() string {
	return fmt.Sprintf(`<version epoch="%d" ver="%s" rel="%s"/>`, p.pkg.Epoch(), esc(p.pkg.Version()), esc(p.pkg.Release()))
}

func depFlags(flags int) string {
	switch {
	case flags&rpm.DepFlagLesserOrEqual == rpm.DepFlagLesserOrEqual:
		return "LE"
	case flags&rpm.DepFlagGreaterOrEqual == rpm.DepFlagGreaterOrEqual:
		return "GE"
	case flags&rpm.DepFlagLesser != 0:
		return "LT"
	case flags&rpm.DepFlagGreater != 0:
		return "GT"
	case flags&rpm.DepFlagEqual != 0:
		return "EQ"
	}
	return ""
}

func depEntries(deps []rpm.Dependency, requires bool) string {
	var b strings.Builder
	seen := map[string]bool{}
	for _, d := range deps {
		// rpmlib() requirements are about the rpm program, not about packages.
		if requires && (d.Flags()&rpm.DepFlagRpmlib != 0 || strings.HasPrefix(d.Name(), "rpmlib(")) {
			continue
		}
		entry := fmt.Sprintf(`name="%s"`, esc(d.Name()))
		if f := depFlags(d.Flags()); f != "" && d.Version() != "" {
			entry += fmt.Sprintf(` flags="%s" epoch="%d" ver="%s"`, f, d.Epoch(), esc(d.Version()))
			if d.Release() != "" {
				entry += fmt.Sprintf(` rel="%s"`, esc(d.Release()))
			}
		}
		if requires && d.Flags()&(rpm.DepFlagPrereq|rpm.DepFlagScriptPre|rpm.DepFlagScriptPost) != 0 {
			entry += ` pre="1"`
		}
		if seen[entry] {
			continue
		}
		seen[entry] = true
		b.WriteString("      <rpm:entry " + entry + "/>\n")
	}
	return b.String()
}

// primaryFile says whether a path belongs in primary.xml, by the rule every
// repository uses: programs and configuration, which other packages may
// depend on by path.
func primaryFile(name string) bool {
	return strings.HasPrefix(name, "/etc/") || strings.Contains(name, "bin/") || name == "/usr/lib/sendmail"
}

func fileEntries(p rpmPackage, primaryOnly bool) string {
	var b strings.Builder
	for _, f := range p.pkg.Files() {
		if primaryOnly && !primaryFile(f.Name()) {
			continue
		}
		if f.IsDir() {
			fmt.Fprintf(&b, "    <file type=\"dir\">%s</file>\n", esc(f.Name()))
		} else {
			fmt.Fprintf(&b, "    <file>%s</file>\n", esc(f.Name()))
		}
	}
	return b.String()
}

func buildYum(paths []string, out string, s *signer, now time.Time) error {
	var pkgs []rpmPackage
	for _, path := range paths {
		p := rpmPackage{file: filepath.Base(path)}
		if !plainName(p.file) {
			return fmt.Errorf("%s: the file name has characters a repository path cannot carry", p.file)
		}
		var err error
		if p.pkg, err = rpm.Open(path); err != nil {
			return fmt.Errorf("%s: %w", p.file, err)
		}
		if p.sha256, p.size, err = sumFile(path); err != nil {
			return err
		}
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		p.mtime = info.ModTime().Unix()
		if err := copyFile(path, filepath.Join(out, "Packages", p.file)); err != nil {
			return err
		}
		pkgs = append(pkgs, p)
	}
	sort.Slice(pkgs, func(i, j int) bool { return pkgs[i].file < pkgs[j].file })

	var primary, filelists, other strings.Builder
	fmt.Fprintf(&primary, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<metadata xmlns=\"http://linux.duke.edu/metadata/common\" xmlns:rpm=\"http://linux.duke.edu/metadata/rpm\" packages=\"%d\">\n", len(pkgs))
	fmt.Fprintf(&filelists, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<filelists xmlns=\"http://linux.duke.edu/metadata/filelists\" packages=\"%d\">\n", len(pkgs))
	fmt.Fprintf(&other, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<otherdata xmlns=\"http://linux.duke.edu/metadata/other\" packages=\"%d\">\n", len(pkgs))
	for _, p := range pkgs {
		start, end := p.pkg.HeaderRange()
		group := "Unspecified"
		if g := p.pkg.Groups(); len(g) > 0 && g[0] != "" {
			group = g[0]
		}
		fmt.Fprintf(&primary, "<package type=\"rpm\">\n  <name>%s</name>\n  <arch>%s</arch>\n  %s\n  <checksum type=\"sha256\" pkgid=\"YES\">%s</checksum>\n",
			esc(p.pkg.Name()), esc(p.pkg.Architecture()), p.versionTag(), p.sha256)
		fmt.Fprintf(&primary, "  <summary>%s</summary>\n  <description>%s</description>\n  <packager>%s</packager>\n  <url>%s</url>\n",
			esc(p.pkg.Summary()), esc(p.pkg.Description()), esc(p.pkg.Packager()), esc(p.pkg.URL()))
		fmt.Fprintf(&primary, "  <time file=\"%d\" build=\"%d\"/>\n  <size package=\"%d\" installed=\"%d\" archive=\"%d\"/>\n  <location href=\"Packages/%s\"/>\n",
			p.mtime, p.pkg.BuildTime().Unix(), p.size, p.pkg.Size(), p.pkg.ArchiveSize(), esc(p.file))
		fmt.Fprintf(&primary, "  <format>\n    <rpm:license>%s</rpm:license>\n    <rpm:vendor>%s</rpm:vendor>\n    <rpm:group>%s</rpm:group>\n    <rpm:buildhost>%s</rpm:buildhost>\n    <rpm:sourcerpm>%s</rpm:sourcerpm>\n    <rpm:header-range start=\"%d\" end=\"%d\"/>\n",
			esc(p.pkg.License()), esc(p.pkg.Vendor()), esc(group), esc(p.pkg.BuildHost()), esc(p.pkg.SourceRPM()), start, end)
		if e := depEntries(p.pkg.Provides(), false); e != "" {
			primary.WriteString("    <rpm:provides>\n" + e + "    </rpm:provides>\n")
		}
		if e := depEntries(p.pkg.Requires(), true); e != "" {
			primary.WriteString("    <rpm:requires>\n" + e + "    </rpm:requires>\n")
		}
		primary.WriteString(fileEntries(p, true) + "  </format>\n</package>\n")

		id := fmt.Sprintf(`<package pkgid="%s" name="%s" arch="%s">`, p.sha256, esc(p.pkg.Name()), esc(p.pkg.Architecture()))
		filelists.WriteString(id + "\n  " + p.versionTag() + "\n" + fileEntries(p, false) + "</package>\n")
		other.WriteString(id + "\n  " + p.versionTag() + "\n</package>\n")
	}
	primary.WriteString("</metadata>\n")
	filelists.WriteString("</filelists>\n")
	other.WriteString("</otherdata>\n")

	var repomd strings.Builder
	fmt.Fprintf(&repomd, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<repomd xmlns=\"http://linux.duke.edu/metadata/repo\" xmlns:rpm=\"http://linux.duke.edu/metadata/rpm\">\n  <revision>%d</revision>\n", now.Unix())
	for _, part := range []struct{ kind, body string }{{"primary", primary.String()}, {"filelists", filelists.String()}, {"other", other.String()}} {
		plain := []byte(part.body)
		packed, err := gz(plain)
		if err != nil {
			return err
		}
		// The checksum in the name lets a cache keep the file for ever.
		href := "repodata/" + sum(packed) + "-" + part.kind + ".xml.gz"
		if err := writeFile(filepath.Join(out, href), packed); err != nil {
			return err
		}
		fmt.Fprintf(&repomd, "  <data type=\"%s\">\n    <checksum type=\"sha256\">%s</checksum>\n    <open-checksum type=\"sha256\">%s</open-checksum>\n    <location href=\"%s\"/>\n    <timestamp>%d</timestamp>\n    <size>%d</size>\n    <open-size>%d</open-size>\n  </data>\n",
			part.kind, sum(packed), sum(plain), href, now.Unix(), len(packed), len(plain))
	}
	repomd.WriteString("</repomd>\n")
	if err := writeFile(filepath.Join(out, "repodata", "repomd.xml"), []byte(repomd.String())); err != nil {
		return err
	}
	if s == nil {
		return nil
	}
	sig, err := s.detachSign([]byte(repomd.String()))
	if err != nil {
		return err
	}
	return writeFile(filepath.Join(out, "repodata", "repomd.xml.asc"), sig)
}
