package main

import (
	"bytes"
	"compress/gzip"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/goreleaser/nfpm/v2"
	_ "github.com/goreleaser/nfpm/v2/deb"
	"github.com/goreleaser/nfpm/v2/files"
	_ "github.com/goreleaser/nfpm/v2/rpm"
)

var when = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

const validFor = 14 * 24 * time.Hour

// makePackages builds a small deb and rpm for each architecture with the same
// library the real packages are built with.
func makePackages(t *testing.T, dir string) {
	t.Helper()
	payload := filepath.Join(t.TempDir(), "tool")
	if err := os.WriteFile(payload, []byte("#!/bin/sh\necho hello\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, format := range []string{"deb", "rpm"} {
			info := nfpm.WithDefaults(&nfpm.Info{
				Name: "sysward-agent", Arch: arch, Platform: "linux", Version: "20261208", VersionSchema: "none", Release: "1",
				Maintainer: "SysWard <support@sysward.com>", Vendor: "SysWard", Homepage: "https://sysward.com", License: "Proprietary",
				Description: "SysWard agent\nA <test> & package.",
				Overridables: nfpm.Overridables{
					Depends: []string{map[string]string{"deb": "cron | cron-daemon", "rpm": "cronie"}[format]},
					Contents: files.Contents{
						{Source: payload, Destination: "/usr/sbin/sysward-agent-setup", FileInfo: &files.ContentFileInfo{Mode: 0o755}},
						{Source: payload, Destination: "/usr/lib/sysward-agent/sysward", FileInfo: &files.ContentFileInfo{Mode: 0o755}},
					},
				},
			})
			if err := nfpm.PrepareForPackager(info, format); err != nil {
				t.Fatal(err)
			}
			packager, err := nfpm.Get(format)
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.Create(filepath.Join(dir, packager.ConventionalFileName(info)))
			if err != nil {
				t.Fatal(err)
			}
			if err := packager.Package(info, f); err != nil {
				t.Fatalf("%s %s: %v", format, arch, err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func read(t *testing.T, parts ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(parts...))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func gunzip(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUnsignedRepositories(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	makePackages(t, in)
	// Things that are not packages are ignored, and old output is replaced.
	os.WriteFile(filepath.Join(in, "notes.txt"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(out, "apt", "stale"), 0o755)
	os.WriteFile(filepath.Join(out, "kept.txt"), []byte("x"), 0o644)

	res, err := build(in, out, nil, when, validFor)
	if err != nil {
		t.Fatal(err)
	}
	if res.debs != 2 || res.rpms != 2 {
		t.Fatalf("result = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(out, "apt", "stale")); !os.IsNotExist(err) {
		t.Error("old apt output was not replaced")
	}
	if _, err := os.Stat(filepath.Join(out, "kept.txt")); err != nil {
		t.Error("a file that is not ours was removed")
	}

	// apt: Release names every index with its real size and checksum.
	release := string(read(t, out, "apt", "dists", "stable", "Release"))
	for _, want := range []string{"Suite: stable\n", "Architectures: amd64 arm64\n", "Components: main\n", "Date: Tue, 08 Dec 2026 12:00:00 UTC\n", "Valid-Until: Tue, 22 Dec 2026 12:00:00 UTC\n", "SHA256:\n"} {
		if !strings.Contains(release, want) {
			t.Errorf("Release lacks %q:\n%s", want, release)
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		rel := "main/binary-" + arch + "/Packages"
		plain := read(t, out, "apt", "dists", "stable", rel)
		packed := read(t, out, "apt", "dists", "stable", rel+".gz")
		if !bytes.Equal(gunzip(t, packed), plain) {
			t.Errorf("%s.gz is not %s", rel, rel)
		}
		for name, data := range map[string][]byte{rel: plain, rel + ".gz": packed} {
			line := " " + sum(data) + " " + itoa(len(data)) + " " + name + "\n"
			if !strings.Contains(release, line) {
				t.Errorf("Release does not carry %q", line)
			}
		}
		index := string(plain)
		deb := "sysward-agent_20261208-1_" + arch + ".deb"
		pool := "pool/main/s/sysward-agent/" + deb
		digest, size, err := sumFile(filepath.Join(out, "apt", pool))
		if err != nil {
			t.Fatalf("the package is not in the pool: %v", err)
		}
		for _, want := range []string{"Package: sysward-agent\n", "Version: 20261208-1\n", "Architecture: " + arch + "\n", "Depends: cron | cron-daemon\n",
			"Filename: " + pool + "\n", "Size: " + itoa(int(size)) + "\n", "SHA256: " + digest + "\n"} {
			if !strings.Contains(index, want) {
				t.Errorf("%s lacks %q:\n%s", rel, want, index)
			}
		}
		if strings.Count(index, "Package: ") != 1 || !strings.HasSuffix(index, "\n\n") {
			t.Errorf("%s should hold one paragraph for its own architecture:\n%s", rel, index)
		}
	}
	for _, name := range []string{"InRelease", "Release.gpg"} {
		if _, err := os.Stat(filepath.Join(out, "apt", "dists", "stable", name)); !os.IsNotExist(err) {
			t.Errorf("%s exists in an unsigned repository", name)
		}
	}
	if _, err := os.Stat(filepath.Join(out, keyArmored)); !os.IsNotExist(err) {
		t.Error("a public key exists in an unsigned repository")
	}

	// yum: repomd.xml names each part with its real checksums and sizes.
	var repomd struct {
		Data []struct {
			Type     string `xml:"type,attr"`
			Checksum string `xml:"checksum"`
			Open     string `xml:"open-checksum"`
			Location struct {
				Href string `xml:"href,attr"`
			} `xml:"location"`
			Size     int `xml:"size"`
			OpenSize int `xml:"open-size"`
		} `xml:"data"`
	}
	if err := xml.Unmarshal(read(t, out, "yum", "repodata", "repomd.xml"), &repomd); err != nil {
		t.Fatal(err)
	}
	parts := map[string][]byte{}
	for _, d := range repomd.Data {
		packed := read(t, out, "yum", d.Location.Href)
		plain := gunzip(t, packed)
		if sum(packed) != d.Checksum || sum(plain) != d.Open || len(packed) != d.Size || len(plain) != d.OpenSize {
			t.Errorf("repomd.xml is wrong about %s", d.Type)
		}
		if !strings.Contains(d.Location.Href, d.Checksum) {
			t.Errorf("%s does not carry its checksum in its name", d.Location.Href)
		}
		parts[d.Type] = plain
	}
	if len(parts) != 3 || parts["primary"] == nil || parts["filelists"] == nil || parts["other"] == nil {
		t.Fatalf("repomd.xml lists %d parts", len(parts))
	}
	var primary struct {
		Count    int `xml:"packages,attr"`
		Packages []struct {
			Name    string `xml:"name"`
			Arch    string `xml:"arch"`
			Version struct {
				Epoch string `xml:"epoch,attr"`
				Ver   string `xml:"ver,attr"`
				Rel   string `xml:"rel,attr"`
			} `xml:"version"`
			Checksum    string `xml:"checksum"`
			Description string `xml:"description"`
			Location    struct {
				Href string `xml:"href,attr"`
			} `xml:"location"`
			Size struct {
				Package int64 `xml:"package,attr"`
			} `xml:"size"`
			Format struct {
				Range struct {
					Start int `xml:"start,attr"`
					End   int `xml:"end,attr"`
				} `xml:"header-range"`
				Requires []struct {
					Name string `xml:"name,attr"`
				} `xml:"requires>entry"`
				Provides []struct {
					Name  string `xml:"name,attr"`
					Flags string `xml:"flags,attr"`
					Ver   string `xml:"ver,attr"`
				} `xml:"provides>entry"`
				Files []string `xml:"file"`
			} `xml:"format"`
		} `xml:"package"`
	}
	if err := xml.Unmarshal(parts["primary"], &primary); err != nil {
		t.Fatalf("primary.xml does not parse: %v", err)
	}
	if primary.Count != 2 || len(primary.Packages) != 2 {
		t.Fatalf("primary.xml lists %d packages", len(primary.Packages))
	}
	archs := map[string]bool{}
	for _, p := range primary.Packages {
		archs[p.Arch] = true
		digest, size, err := sumFile(filepath.Join(out, "yum", p.Location.Href))
		if err != nil {
			t.Fatalf("the package is not where primary.xml says: %v", err)
		}
		if p.Name != "sysward-agent" || p.Version.Ver != "20261208" || p.Version.Rel != "1" || p.Version.Epoch != "0" || p.Checksum != digest || p.Size.Package != size {
			t.Errorf("primary.xml entry is wrong: %+v", p)
		}
		if !strings.Contains(p.Description, "A <test> & package.") {
			t.Errorf("the description was not escaped and read back whole: %q", p.Description)
		}
		if p.Format.Range.Start <= 0 || p.Format.Range.End <= p.Format.Range.Start || int64(p.Format.Range.End) > size {
			t.Errorf("header range %+v is not inside the package", p.Format.Range)
		}
		requires := ""
		for _, r := range p.Format.Requires {
			requires += r.Name + " "
		}
		if !strings.Contains(requires, "cronie") || strings.Contains(requires, "rpmlib(") {
			t.Errorf("requires = %q", requires)
		}
		self := false
		for _, pr := range p.Format.Provides {
			self = self || (pr.Name == "sysward-agent" && pr.Flags == "EQ" && pr.Ver == "20261208")
		}
		if !self {
			t.Errorf("the package does not provide itself: %+v", p.Format.Provides)
		}
		// Only programs and configuration are listed in primary.xml.
		if len(p.Format.Files) != 1 || p.Format.Files[0] != "/usr/sbin/sysward-agent-setup" {
			t.Errorf("primary files = %v", p.Format.Files)
		}
	}
	if !archs["x86_64"] || !archs["aarch64"] {
		t.Errorf("architectures = %v", archs)
	}
	if !strings.Contains(string(parts["filelists"]), "<file>/usr/lib/sysward-agent/sysward</file>") {
		t.Error("filelists.xml does not list every file")
	}
	if _, err := os.Stat(filepath.Join(out, "yum", "repodata", "repomd.xml.asc")); !os.IsNotExist(err) {
		t.Error("repomd.xml.asc exists in an unsigned repository")
	}

	// The same packages and time give the same bytes.
	again := t.TempDir()
	if _, err := build(in, again, nil, when, validFor); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"apt/dists/stable/Release", "yum/repodata/repomd.xml"} {
		if !bytes.Equal(read(t, out, name), read(t, again, name)) {
			t.Errorf("%s differs between two runs", name)
		}
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func testKey(t *testing.T, passphrase string) (path string, ring openpgp.EntityList) {
	t.Helper()
	e, err := openpgp.NewEntity("SysWard test", "", "packages-test@example.invalid", &packet.Config{RSABits: 2048})
	if err != nil {
		t.Fatal(err)
	}
	var public bytes.Buffer
	if err := e.Serialize(&public); err != nil {
		t.Fatal(err)
	}
	ring, err = openpgp.ReadKeyRing(&public)
	if err != nil {
		t.Fatal(err)
	}
	if passphrase != "" {
		if err := e.EncryptPrivateKeys([]byte(passphrase), nil); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	w, err := armor.Encode(&buf, openpgp.PrivateKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.SerializePrivateWithoutSigning(w, nil); err != nil {
		t.Fatal(err)
	}
	w.Close()
	path = filepath.Join(t.TempDir(), "key.asc")
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, ring
}

func TestSignedRepositories(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	makePackages(t, in)
	keyPath, ring := testKey(t, "open sesame")
	s, err := loadSigner(keyPath, "open sesame")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := build(in, out, s, when, validFor); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(out, "apt", "dists", "stable")
	release := read(t, dist, "Release")

	if _, err := openpgp.CheckArmoredDetachedSignature(ring, bytes.NewReader(release), bytes.NewReader(read(t, dist, "Release.gpg")), nil); err != nil {
		t.Errorf("Release.gpg does not verify: %v", err)
	}
	block, rest := clearsign.Decode(read(t, dist, "InRelease"))
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatal("InRelease is not one clear-signed message")
	}
	if !bytes.Equal(block.Plaintext, release) {
		t.Error("InRelease does not carry the Release file")
	}
	if _, err := block.VerifySignature(ring, nil); err != nil {
		t.Errorf("InRelease does not verify: %v", err)
	}
	// Valid-Until is part of what is signed.
	if !bytes.Contains(block.Plaintext, []byte("\nValid-Until: Tue, 22 Dec 2026 12:00:00 UTC\n")) {
		t.Error("the signed Release has no Valid-Until")
	}
	repomd := read(t, out, "yum", "repodata", "repomd.xml")
	if _, err := openpgp.CheckArmoredDetachedSignature(ring, bytes.NewReader(repomd), bytes.NewReader(read(t, out, "yum", "repodata", "repomd.xml.asc")), nil); err != nil {
		t.Errorf("repomd.xml.asc does not verify: %v", err)
	}
	// A changed file no longer verifies.
	if _, err := openpgp.CheckArmoredDetachedSignature(ring, bytes.NewReader(append(repomd, ' ')), bytes.NewReader(read(t, out, "yum", "repodata", "repomd.xml.asc")), nil); err == nil {
		t.Error("a changed repomd.xml still verifies")
	}

	// The published key is the public half only, in both forms.
	armored := read(t, out, keyArmored)
	if !bytes.Contains(armored, []byte("BEGIN PGP PUBLIC KEY BLOCK")) || bytes.Contains(armored, []byte("PRIVATE")) {
		t.Error("the armored key is not a public key")
	}
	for name, readRing := range map[string]func() (openpgp.EntityList, error){
		keyArmored: func() (openpgp.EntityList, error) { return openpgp.ReadArmoredKeyRing(bytes.NewReader(armored)) },
		keyBinary: func() (openpgp.EntityList, error) {
			return openpgp.ReadKeyRing(bytes.NewReader(read(t, out, keyBinary)))
		},
	} {
		published, err := readRing()
		if err != nil || len(published) != 1 {
			t.Fatalf("%s: %v", name, err)
		}
		if published[0].PrivateKey != nil {
			t.Errorf("%s carries the private key", name)
		}
		if _, err := openpgp.CheckArmoredDetachedSignature(published, bytes.NewReader(release), bytes.NewReader(read(t, dist, "Release.gpg")), nil); err != nil {
			t.Errorf("%s does not verify the repository: %v", name, err)
		}
	}
}

func TestSigningKeyProblemsAreSaidPlainly(t *testing.T) {
	locked, _ := testKey(t, "open sesame")
	for name, tc := range map[string]struct{ path, passphrase, want string }{
		"no passphrase":    {locked, "", "PACKAGE_SIGNING_PASSPHRASE"},
		"wrong passphrase": {locked, "guess", "does not open the key"},
		"no file":          {filepath.Join(t.TempDir(), "none.asc"), "", "signing key"},
	} {
		_, err := loadSigner(tc.path, tc.passphrase)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
		if err != nil && tc.passphrase != "" && strings.Contains(err.Error(), tc.passphrase) {
			t.Errorf("%s: the passphrase is in the error", name)
		}
	}
	notKey := filepath.Join(t.TempDir(), "x.asc")
	os.WriteFile(notKey, []byte("hello"), 0o600)
	if _, err := loadSigner(notKey, ""); err == nil || !strings.Contains(err.Error(), "not an armored OpenPGP key") {
		t.Errorf("not a key: %v", err)
	}
	// A public key cannot sign.
	_, ring := testKey(t, "")
	var pub bytes.Buffer
	w, _ := armor.Encode(&pub, openpgp.PublicKeyType, nil)
	ring[0].Serialize(w)
	w.Close()
	public := filepath.Join(t.TempDir(), "pub.asc")
	os.WriteFile(public, pub.Bytes(), 0o600)
	if _, err := loadSigner(public, ""); err == nil || !strings.Contains(err.Error(), "private key is needed") {
		t.Errorf("public key: %v", err)
	}
}

func TestBadInput(t *testing.T) {
	if _, err := build(t.TempDir(), t.TempDir(), nil, when, validFor); err == nil || !strings.Contains(err.Error(), "no .deb or .rpm") {
		t.Errorf("empty directory: %v", err)
	}
	in := t.TempDir()
	os.WriteFile(filepath.Join(in, "broken.deb"), []byte("not an archive"), 0o644)
	if _, err := build(in, t.TempDir(), nil, when, validFor); err == nil {
		t.Error("a file that is not a deb was accepted")
	}
	in = t.TempDir()
	os.WriteFile(filepath.Join(in, "broken.rpm"), []byte("not an rpm"), 0o644)
	if _, err := build(in, t.TempDir(), nil, when, validFor); err == nil {
		t.Error("a file that is not an rpm was accepted")
	}
	for name, want := range map[string]bool{"sysward-agent": true, "amd64": true, "a.b+c_d": true, "": false, "../x": false, "a/b": false, ".hidden": false, "a b": false} {
		if plainName(name) != want {
			t.Errorf("plainName(%q) = %v", name, !want)
		}
	}
}

func TestValidUntilFollowsThePeriod(t *testing.T) {
	in, out := t.TempDir(), t.TempDir()
	makePackages(t, in)
	if _, err := build(in, out, nil, when, 3*24*time.Hour); err != nil {
		t.Fatal(err)
	}
	if release := string(read(t, out, "apt", "dists", "stable", "Release")); !strings.Contains(release, "Valid-Until: Fri, 11 Dec 2026 12:00:00 UTC\n") {
		t.Errorf("Release has the wrong Valid-Until:\n%s", release)
	}
}
