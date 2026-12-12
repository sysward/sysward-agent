package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMacOSAgentSelfUpdate(t *testing.T) {
	artifact := []byte("replacement agent")
	digest := sha256.Sum256(artifact)
	manifest := fmt.Sprintf("20 %x\n", digest)
	// The release this build follows is keyed by its own architecture, so the
	// server serves the paths for runtime.GOARCH and nothing else.
	wantManifest, wantDirectory := "macos-arm64.release", "macos-arm64"
	if runtime.GOARCH == "amd64" {
		wantManifest, wantDirectory = "macos-amd64.release", "macos-amd64"
	}
	var requests int32
	var corrupt int32
	release := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + wantManifest:
			fmt.Fprint(w, manifest)
		case "/" + wantDirectory + "/20/sysward":
			atomic.AddInt32(&requests, 1)
			if atomic.LoadInt32(&corrupt) != 0 {
				w.Write([]byte("corrupt transfer"))
			} else {
				w.Write(artifact)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer release.Close()
	base, err := agentReleaseBase(release.URL)
	require.NoError(t, err)
	target := filepath.Join(t.TempDir(), "sysward")
	require.NoError(t, os.WriteFile(target, []byte("currently installed"), 0755))

	verify := func(_ context.Context, path string, version int64) error {
		require.Equal(t, int64(20), version)
		proposed, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, artifact, proposed)
		return nil
	}
	run := func(current int64, verify func(context.Context, string, int64) error) (bool, error) {
		return updateMacOSAgent(context.Background(), release.Client(), base, target, current, verify)
	}

	rejected, err := run(19, func(context.Context, string, int64) error { return errors.New("invalid code signature") })
	require.Error(t, err)
	require.False(t, rejected)
	installed, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "currently installed", string(installed))

	atomic.StoreInt32(&corrupt, 1)
	rejected, err = run(19, verify)
	require.Error(t, err)
	require.False(t, rejected)
	installed, err = os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "currently installed", string(installed))

	atomic.StoreInt32(&corrupt, 0)
	updated, err := run(19, verify)
	require.NoError(t, err)
	require.True(t, updated)
	installed, err = os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, artifact, installed)

	updated, err = run(21, verify)
	require.NoError(t, err)
	require.False(t, updated)
	require.Equal(t, int32(3), atomic.LoadInt32(&requests))
}

func TestMacReleasePaths(t *testing.T) {
	for _, tc := range []struct {
		goarch, manifest, directory string
	}{
		{"arm64", "macos-arm64.release", "macos-arm64"},
		{"amd64", "macos-amd64.release", "macos-amd64"},
	} {
		manifest, directory, err := macReleasePaths(tc.goarch)
		require.NoError(t, err, tc.goarch)
		require.Equal(t, tc.manifest, manifest, tc.goarch)
		require.Equal(t, tc.directory, directory, tc.goarch)
	}
	for _, goarch := range []string{"", "386", "arm", "ppc64le", "ARM64", "x86_64"} {
		manifest, directory, err := macReleasePaths(goarch)
		require.Error(t, err, goarch)
		require.Empty(t, manifest)
		require.Empty(t, directory)
	}
}

// Each architecture fetches its own manifest and its own binary, and never the
// other's. An architecture with no release fetches nothing.
func TestMacOSAgentSelfUpdateUsesTheArchitecturesRelease(t *testing.T) {
	for _, goarch := range []string{"arm64", "amd64"} {
		t.Run(goarch, func(t *testing.T) {
			artifact := []byte("replacement agent for " + goarch)
			digest := sha256.Sum256(artifact)
			var paths []string
			release := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/macos-" + goarch + ".release":
					fmt.Fprintf(w, "20 %x\n", digest)
				case "/macos-" + goarch + "/20/sysward":
					w.Write(artifact)
				default:
					http.NotFound(w, r)
				}
			}))
			defer release.Close()
			base, err := agentReleaseBase(release.URL)
			require.NoError(t, err)
			target := filepath.Join(t.TempDir(), "sysward")
			require.NoError(t, os.WriteFile(target, []byte("installed"), 0755))

			updated, err := updateMacOSAgentFor(goarch, context.Background(), release.Client(), base, target, 19,
				func(context.Context, string, int64) error { return nil })
			require.NoError(t, err)
			require.True(t, updated)
			require.Equal(t, []string{"/macos-" + goarch + ".release", "/macos-" + goarch + "/20/sysward"}, paths)
			got, err := os.ReadFile(target)
			require.NoError(t, err)
			require.Equal(t, artifact, got)
		})
	}

	paths := 0
	release := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { paths++ }))
	defer release.Close()
	base, err := agentReleaseBase(release.URL)
	require.NoError(t, err)
	updated, err := updateMacOSAgentFor("386", context.Background(), release.Client(), base, filepath.Join(t.TempDir(), "sysward"), 19,
		func(context.Context, string, int64) error { return nil })
	require.Error(t, err)
	require.False(t, updated)
	require.Zero(t, paths, "no request for an architecture without a release")
}

func TestMacSignatureRequiredOnlyOnAppleSilicon(t *testing.T) {
	require.True(t, macSignatureRequired("arm64"))
	require.False(t, macSignatureRequired("amd64"))
}

// The rule above rests on what the Go linker does: it signs darwin/arm64
// builds and leaves darwin/amd64 builds unsigned. On a Mac, build one of each
// and ask codesign, so a toolchain that changes either half fails here and not
// on a customer's Mac, where the installer and the updater make this check.
func TestGoSignsAppleSiliconBuildsAndNotIntelBuilds(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs codesign")
	}
	if testing.Short() {
		t.Skip("builds two binaries")
	}
	dir := t.TempDir()
	source := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(source, []byte("package main\n\nfunc main() {}\n"), 0600))
	for goarch, signed := range map[string]bool{"arm64": true, "amd64": false} {
		binary := filepath.Join(dir, "probe_"+goarch)
		build := exec.Command("go", "build", "-o", binary, source)
		build.Env = append(os.Environ(), "GOOS=darwin", "GOARCH="+goarch, "CGO_ENABLED=0")
		out, err := build.CombinedOutput()
		require.NoError(t, err, string(out))
		err = exec.Command("/usr/bin/codesign", "--verify", "--strict", binary).Run()
		require.Equal(t, signed, err == nil, "darwin/%s signed", goarch)
		require.Equal(t, signed, macSignatureRequired(goarch), "the check asked of darwin/%s", goarch)
	}
}

// buildVersionProbe builds, for this machine's own architecture, a program that
// answers -version the way a real agent does.
func buildVersionProbe(t *testing.T, version int64) string {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "main.go")
	program := fmt.Sprintf("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"SysWard Agent v%d\") }\n", version)
	require.NoError(t, os.WriteFile(source, []byte(program), 0600))
	binary := filepath.Join(dir, "probe")
	build := exec.Command("go", "build", "-o", binary, source)
	build.Env = append(os.Environ(), "GOOS=darwin", "GOARCH="+runtime.GOARCH, "CGO_ENABLED=0")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))
	return binary
}

// verifyMacOSAgent is what the updater and installer run on a downloaded agent.
// Every other test injects its own verify, so this is the one that pins the real
// thing: the version is checked, and on Apple Silicon a binary without a valid
// code signature is refused (the kernel would not run it for the customer).
func TestVerifyMacOSAgentChecksVersionAndSignature(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs codesign")
	}
	if testing.Short() {
		t.Skip("builds a binary")
	}
	binary := buildVersionProbe(t, 42)
	ctx := context.Background()

	require.NoError(t, verifyMacOSAgent(ctx, binary, 42), "the right version is accepted")
	err := verifyMacOSAgent(ctx, binary, 43)
	require.Error(t, err)
	require.Contains(t, err.Error(), "wrong version", "a different version is refused")

	if runtime.GOARCH != "arm64" {
		return
	}
	unsigned := filepath.Join(t.TempDir(), "unsigned")
	data, err := os.ReadFile(binary)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(unsigned, data, 0700))
	out, err := exec.Command("/usr/bin/codesign", "--remove-signature", unsigned).CombinedOutput()
	require.NoError(t, err, string(out))
	require.Error(t, exec.Command("/usr/bin/codesign", "--verify", "--strict", unsigned).Run(), "the copy really is unsigned")

	err = verifyMacOSAgent(ctx, unsigned, 42)
	require.Error(t, err)
	require.Contains(t, err.Error(), "code signature", "refused by the signature check, not by running it")
}
