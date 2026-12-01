package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseAppleUpdates(t *testing.T) {
	const offers = `Software Update Tool

Finding available software
Software Update found the following new or updated software:
* Label: Safari27.2TahoeAuto-27.2
  Title: Safari, Version: 27.2, Size: 250130KiB, Recommended: YES,
* Label: macOS Tahoe 26.7.3-25G342
  Title: macOS Tahoe 26.7.3, Version: 26.7.3, Size: 3107325KiB, Recommended: YES, Action: restart,
* Label: macOS 27.2.1-26B131
  Title: macOS 27.2.1, Version: 27.2.1, Size: 11188513KiB, Recommended: YES, Action: restart,
`
	updates, err := parseAppleUpdates(offers)
	require.NoError(t, err)
	require.Equal(t, []OsPackage{
		{Name: "Safari27.2TahoeAuto-27.2", Candidate_version: "27.2", Section: "Apple software", Source: "softwareupdate"},
		{Name: "macOS Tahoe 26.7.3-25G342", Candidate_version: "26.7.3", Section: "macOS", Source: "softwareupdate"},
		{Name: "macOS 27.2.1-26B131", Candidate_version: "27.2.1", Section: "macOS", Source: "softwareupdate"},
	}, updates)

	updates, err = parseAppleUpdates("Finding available software\nNo new software available.\n")
	require.NoError(t, err)
	require.Empty(t, updates)
	_, err = parseAppleUpdates(offers + "* Label: Incomplete\n")
	require.Error(t, err)
	_, err = parseAppleUpdates("Finding available software\n")
	require.Error(t, err)
}

func TestMacOSReceipts(t *testing.T) {
	previousRunner := runner
	t.Cleanup(func() { runner = previousRunner })
	mock := new(MockRunner)
	runner = mock
	mock.On("Run", "/usr/bin/sw_vers", []string{}).
		Return("ProductName:\tmacOS\nProductVersion:\t26.6.2\nBuildVersion:\t25G83\n", nil).Once()
	mock.On("Run", "/usr/sbin/pkgutil", []string{"--pkgs"}).
		Return("com.apple.files.data-template\n", nil).Once()
	mock.On("Run", "/usr/sbin/pkgutil", []string{"--pkg-info", "com.apple.files.data-template"}).
		Return("package-id: com.apple.files.data-template\nversion: 26.6.2\n", nil).Once()

	require.Equal(t, "26.6.2 (25G83)", macOSRelease()["VERSION_ID"])
	manager := &MacOSPackageManager{}
	require.Contains(t, manager.BuildInstalledInventory(), InstalledPackage{
		Name: "com.apple.files.data-template", Version: "26.6.2", Source: "pkgutil",
	})
	require.Contains(t, manager.BuildInstalledPackageList(), "com.apple.files.data-template")
	require.ErrorIs(t, manager.UpdatePackage("macOS"), errMacOSReadOnly)
	mock.AssertExpectations(t)
}

func TestHomebrewInventory(t *testing.T) {
	prefix := t.TempDir()
	for _, name := range []string{"Cellar/foo/1.0", "Cellar/foo/1.1", "Cellar/foo/incomplete", "Caskroom/bar/.metadata/2.0"} {
		require.NoError(t, os.MkdirAll(filepath.Join(prefix, name), 0755))
	}
	for _, version := range []string{"1.0", "1.1"} {
		require.NoError(t, os.WriteFile(filepath.Join(prefix, "Cellar", "foo", version, "INSTALL_RECEIPT.json"), []byte("{}"), 0644))
	}
	require.Equal(t, []InstalledPackage{
		{Name: "brew/formula/foo", Version: "1.0", Source: "homebrew", Arch: "arm64"},
		{Name: "brew/formula/foo", Version: "1.1", Source: "homebrew", Arch: "arm64"},
		{Name: "brew/cask/bar", Version: "2.0", Source: "homebrew", Arch: "arm64"},
	}, homebrewInventory(prefix, "arm64"))
}
