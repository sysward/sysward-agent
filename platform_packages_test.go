package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAlpineUpgradeOutputWithPaddedProgress(t *testing.T) {
	match := alpineUpgradeLine.FindStringSubmatch("( 1/17) Upgrading libcrypto3 (3.5.9-r0 -> 3.5.9-r1)")
	require.Len(t, match, 4)
	require.Equal(t, []string{"libcrypto3", "3.5.9-r0", "3.5.9-r1"}, match[1:])
}

func TestAlpineUpgradeIncludesInstalledSubpackages(t *testing.T) {
	r := new(MockRunner)
	previous := runner
	runner = r
	t.Cleanup(func() { runner = previous })
	r.On("Run", "apk", []string{"upgrade", "--", "python3-pyc", "python3", "pyc"}).Return("", nil).Once()

	pm := &AlpinePackageManager{inventory: []InstalledPackage{
		{Name: "python3", Source: "python3"},
		{Name: "python3-pyc", Source: "python3"},
		{Name: "pyc", Source: "python3"},
		{Name: "shadow", Source: "shadow"},
	}}
	require.NoError(t, pm.UpdatePackage("python3-pyc"))
	r.AssertExpectations(t)
}

func TestOpenBSDOnlyReportsUpgradesSelectedByPkg(t *testing.T) {
	r := new(MockRunner)
	previous := runner
	runner = r
	t.Cleanup(func() { runner = previous })
	r.On("Run", "/usr/sbin/pkg_info", []string{"-qa"}).Return(
		"cabextract-1.11\nlibmspack-0.11alphav2\nlibiconv-1.19\n", nil).Once()
	r.On("Run", "/usr/sbin/pkg_add", []string{"-unv"}).Return(`
Update candidates: cabextract-1.11 -> cabextract-1.12
Update candidates: libmspack-0.11alphav2 -> libmspack-0.12alphav2
Update candidates: libiconv-1.19 -> libiconv-1.20
Adding cabextract-1.12:libmspack-0.11alphav2->0.12alphav2(pretending)
Adding cabextract-1.11->1.12(pretending)
`, nil).Once()

	pm := new(OpenBSDPackageManager)
	updates := pm.BuildPackageList()
	require.Len(t, updates, 2)
	require.Equal(t, "cabextract", updates[0].Name)
	require.Equal(t, "1.12", updates[0].Candidate_version)
	require.Equal(t, "libmspack", updates[1].Name)
	require.Equal(t, "0.12alphav2", updates[1].Candidate_version)
	require.Equal(t, Updates{Regular: 2}, pm.UpdateCounts())
	r.AssertExpectations(t)
}

func TestFreeBSDUpgradeDryRunExcludesDowngrades(t *testing.T) {
	r := new(MockRunner)
	previous := runner
	runner = r
	t.Cleanup(func() { runner = previous })
	r.On("Run", "/usr/local/sbin/pkg", []string{"upgrade", "-nU"}).Return(
		"Installed packages to be UPGRADED:\n\ttree: 2.3.1 -> 2.3.2 [FreeBSD]\n\n"+
			"Installed packages to be DOWNGRADED:\n\tnano: 9.3 -> 9.2 [FreeBSD]\n", nil).Once()
	r.On("Run", "/usr/local/sbin/pkg", []string{"query", "%n %v %o %q"}).Return(
		"tree 2.3.1 sysutils/tree FreeBSD:14:amd64\nnano 9.3 editors/nano FreeBSD:14:amd64\n", nil).Once()
	r.On("Run", "/usr/local/sbin/pkg", []string{"audit", "-Fq"}).Return("", nil).Once()

	pm := new(FreeBSDPackageManager)
	updates := pm.BuildPackageList()
	require.Len(t, updates, 1)
	require.Equal(t, "tree", updates[0].Name)
	require.Equal(t, "2.3.2", updates[0].Candidate_version)
	require.Equal(t, "sysutils/tree", updates[0].Source)
	require.Equal(t, []string{"tree", "nano"}, pm.BuildInstalledPackageList())
	r.AssertExpectations(t)
}
