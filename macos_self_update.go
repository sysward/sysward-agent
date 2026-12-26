package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const agentReleaseURL = "https://updates.sysward.com"
const agentBinaryLimit = 128 << 20

func agentReleaseBase(value string) (*url.URL, error) {
	if value == "" {
		value = agentReleaseURL
	}
	base, err := url.Parse(strings.TrimRight(value, "/"))
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("agent release URL must be HTTPS")
	}
	return base, nil
}

func agentReleaseClient() *http.Client {
	return &http.Client{
		Timeout: 2 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 || req.URL.Scheme != "https" || req.URL.Host != via[0].URL.Host {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

func releaseDownload(ctx context.Context, client *http.Client, location string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	response, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("release endpoint returned %s", response.Status)
	}
	return response.Body, nil
}

// macReleasePaths names the release a Mac of the given GOARCH follows: the
// manifest, and the directory holding the versioned binaries. An architecture
// SysWard does not publish for is an error, never a fallback to another build.
func macReleasePaths(goarch string) (manifest, directory string, err error) {
	switch goarch {
	case "arm64":
		return "macos-arm64.release", "macos-arm64", nil
	case "amd64":
		return "macos-amd64.release", "macos-amd64", nil
	}
	return "", "", fmt.Errorf("no macOS agent release for %s", goarch)
}

func updateMacOSAgentFor(goarch string, ctx context.Context, client *http.Client, base *url.URL, destination string, installed int64,
	verify func(context.Context, string, int64) error) (updated, sameRelease bool, err error) {
	release, err := readMacRelease(goarch, ctx, client, base)
	if err != nil || release.version <= installed {
		return false, err == nil && release.version == installed, err
	}
	updated, err = installPinnedBuild(ctx, client, release.url, destination, release.version, release.digest, verify)
	return updated, false, err
}

type macRelease struct {
	version int64
	url     string
	digest  []byte
}

func readMacRelease(goarch string, ctx context.Context, client *http.Client, base *url.URL) (macRelease, error) {
	manifestName, directory, err := macReleasePaths(goarch)
	if err != nil {
		return macRelease{}, err
	}
	manifest, err := releaseDownload(ctx, client, base.String()+"/"+manifestName)
	if err != nil {
		return macRelease{}, err
	}
	data, err := io.ReadAll(io.LimitReader(manifest, 257))
	manifest.Close()
	if err != nil {
		return macRelease{}, err
	}
	fields := strings.Fields(string(data))
	if len(data) > 256 || len(fields) != 2 {
		return macRelease{}, errors.New("invalid macOS agent release manifest")
	}
	version, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil || version <= 0 || fields[0] != strconv.FormatInt(version, 10) {
		return macRelease{}, errors.New("invalid macOS agent release version")
	}
	digest, err := hex.DecodeString(fields[1])
	if err != nil || len(digest) != sha256.Size {
		return macRelease{}, errors.New("invalid macOS agent release checksum")
	}
	return macRelease{version, base.String() + "/" + directory + "/" + fields[0] + "/sysward", digest}, nil
}

func installPinnedBuild(ctx context.Context, client *http.Client, location, destination string, version int64, digest []byte,
	verify func(context.Context, string, int64) error) (bool, error) {
	body, err := releaseDownload(ctx, client, location)
	if err != nil {
		return false, err
	}
	defer body.Close()
	binary, err := os.CreateTemp(filepath.Dir(destination), ".sysward-update-")
	if err != nil {
		return false, err
	}
	defer os.Remove(binary.Name())
	defer binary.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(binary, hash), io.LimitReader(body, agentBinaryLimit+1))
	if err != nil {
		return false, err
	}
	if size == 0 || size > agentBinaryLimit || hex.EncodeToString(hash.Sum(nil)) != hex.EncodeToString(digest) {
		return false, errors.New("agent download failed checksum verification")
	}
	if err := verifyRelease(ctx, client, location, version, binary); err != nil {
		return false, err
	}
	if err := binary.Chmod(0755); err != nil {
		return false, err
	}
	if err := binary.Sync(); err != nil {
		return false, err
	}
	if err := binary.Close(); err != nil {
		return false, err
	}
	if err := verify(ctx, binary.Name(), version); err != nil {
		return false, err
	}
	if err := os.Rename(binary.Name(), destination); err != nil {
		return false, err
	}
	return true, nil
}

// macSignatureRequired says whether a Mac build for goarch carries a code
// signature to check. Apple Silicon refuses to run unsigned code, and the Go
// linker signs every arm64 build. Intel Macs run unsigned code and the linker
// does not sign amd64 builds, so there is no signature to verify there: the
// release checksum is what covers the download on both.
func macSignatureRequired(goarch string) bool {
	return goarch == "arm64"
}

func verifyMacOSAgent(ctx context.Context, path string, version int64) error {
	if macSignatureRequired(runtime.GOARCH) {
		if err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--strict", path).Run(); err != nil {
			return fmt.Errorf("verify macOS agent code signature: %w", err)
		}
	}
	return verifyAgentVersion(ctx, path, version)
}

func verifyAgentVersion(ctx context.Context, path string, version int64) error {
	output, err := exec.CommandContext(ctx, path, "-version").Output()
	if err != nil {
		return fmt.Errorf("run downloaded agent: %w", err)
	}
	if strings.TrimSpace(string(output)) != fmt.Sprintf("SysWard Agent v%d", version) {
		return errors.New("downloaded agent has the wrong version")
	}
	return nil
}
