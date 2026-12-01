package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseHomebrewUpdates(t *testing.T) {
	report := `{
		"formulae": [
			{"name":"tree","installed_versions":["2.2.1"],"current_version":"2.3.2","pinned":false},
			{"name":"owner/tap/tool@3","installed_versions":["3.0","3.1"],"current_version":"3.2","pinned":false},
			{"name":"openssl@3","installed_versions":["3.0"],"current_version":"3.2","pinned":true},
			{"name":"--greedy","installed_versions":["1"],"current_version":"2"},
			{"name":"foo/../bar","installed_versions":["1"],"current_version":"2"}
		],
		"casks": [{"name":"my-app","installed_versions":["1.1,2"],"current_version":"1.2,3","pinned":false}]
	}`
	packages, err := parseHomebrewUpdates([]byte(report), "arm64")
	require.NoError(t, err)
	require.Equal(t, []OsPackage{
		{Name: "brew/arm64/formula/tree", Current_version: "2.2.1", Candidate_version: "2.3.2", Section: "Homebrew formula", Source: "homebrew", Arch: "arm64"},
		{Name: "brew/arm64/formula/owner/tap/tool@3", Current_version: "3.0, 3.1", Candidate_version: "3.2", Section: "Homebrew formula", Source: "homebrew", Arch: "arm64"},
		{Name: "brew/arm64/cask/my-app", Current_version: "1.1,2", Candidate_version: "1.2,3", Section: "Homebrew cask", Source: "homebrew", Arch: "arm64"},
	}, packages)
	_, err = parseHomebrewUpdates([]byte(`{"formulae":[]}`), "arm64")
	require.Error(t, err)
}

func TestHomebrewCommandDropsPrivileges(t *testing.T) {
	repository, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	executable := filepath.Join(repository, "bin", "brew")
	require.NoError(t, os.Mkdir(filepath.Dir(executable), 0700))
	require.NoError(t, os.WriteFile(executable, []byte("dummy executable"), 0700))
	brew := homebrewInstallation{arch: "arm64", repository: repository}
	cmd, err := brew.command(context.Background(), "upgrade", "--formula", "--", "owner/tap/tool@3")
	if os.Getuid() < 500 {
		require.Error(t, err)
		return
	}
	require.NoError(t, err)
	require.Equal(t, "/usr/bin/sudo", cmd.Path)
	require.Equal(t, []string{"/usr/bin/sudo", "-n", "-H", "-u", "#" + strconv.Itoa(os.Getuid()), "--", "/usr/bin/env"}, cmd.Args[:7])
	require.Equal(t, []string{executable, "upgrade", "--formula", "--", "owner/tap/tool@3"}, cmd.Args[len(cmd.Args)-5:])
}
