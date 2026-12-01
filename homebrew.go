package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const homebrewSource = "homebrew"

var homebrewPackageToken = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+@-]*(/[a-zA-Z0-9][a-zA-Z0-9_.+@-]*/[a-zA-Z0-9][a-zA-Z0-9_.+@-]*)?$`)

type homebrewInstallation struct {
	arch, repository string
}

var homebrewInstallations = []homebrewInstallation{
	{"arm64", "/opt/homebrew"},
	{"amd64", "/usr/local/Homebrew"},
}

func (brew homebrewInstallation) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	executable := filepath.Join(brew.repository, "bin", "brew")
	info, err := os.Lstat(executable)
	if err != nil {
		return nil, err
	}
	resolved, err := filepath.EvalSymlinks(executable)
	if err != nil || resolved != executable {
		return nil, errors.New("Homebrew executable must be inside its standard repository")
	}
	repository, err := os.Lstat(brew.repository)
	if err != nil {
		return nil, err
	}
	owner, ok := repository.Sys().(*syscall.Stat_t)
	file, fileOK := info.Sys().(*syscall.Stat_t)
	if !ok || !fileOK || !repository.IsDir() || owner.Uid < 500 || file.Uid != owner.Uid ||
		!info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
		return nil, errors.New("Homebrew must belong to a non-root user")
	}

	// Drop privileges before executing anything in the Homebrew prefix.
	uid := strconv.FormatUint(uint64(owner.Uid), 10)
	command := []string{"-n", "-H", "-u", "#" + uid, "--", "/usr/bin/env",
		"HOMEBREW_NO_ANALYTICS=1", "HOMEBREW_NO_ENV_HINTS=1"}
	if len(args) != 0 && args[0] == "upgrade" {
		command = append(command, "HOMEBREW_NO_INSTALL_CLEANUP=1", "HOMEBREW_NO_INSTALLED_DEPENDENTS_CHECK=1")
	}
	if runtime.GOARCH == "arm64" && brew.arch == "amd64" {
		command = append(command, "/usr/bin/arch", "-x86_64")
	}
	command = append(command, executable)
	return exec.CommandContext(ctx, "/usr/bin/sudo", append(command, args...)...), nil
}

func (brew homebrewInstallation) outdated() ([]OsPackage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cmd, err := brew.command(ctx, "outdated", "--json=v2")
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out, err := cmd.Output()
	if err != nil {
		return nil, homebrewCommandError(ctx, "outdated", out, err)
	}
	return parseHomebrewUpdates(out, brew.arch)
}

type homebrewOffer struct {
	Name              string   `json:"name"`
	InstalledVersions []string `json:"installed_versions"`
	CurrentVersion    string   `json:"current_version"`
	Pinned            bool     `json:"pinned"`
}

func parseHomebrewUpdates(output []byte, arch string) ([]OsPackage, error) {
	var report struct {
		Formulae []homebrewOffer `json:"formulae"`
		Casks    []homebrewOffer `json:"casks"`
	}
	if err := json.Unmarshal(output, &report); err != nil || report.Formulae == nil || report.Casks == nil {
		return nil, errors.New("Homebrew returned an invalid outdated package list")
	}
	var packages []OsPackage
	for _, group := range []struct {
		kind, section string
		offers        []homebrewOffer
	}{
		{"formula", "Homebrew formula", report.Formulae},
		{"cask", "Homebrew cask", report.Casks},
	} {
		for _, offer := range group.offers {
			if offer.Pinned || !homebrewPackageToken.MatchString(offer.Name) ||
				len(offer.InstalledVersions) == 0 || offer.CurrentVersion == "" {
				continue
			}
			packages = append(packages, OsPackage{
				Name:              "brew/" + arch + "/" + group.kind + "/" + offer.Name,
				Current_version:   strings.Join(offer.InstalledVersions, ", "),
				Candidate_version: offer.CurrentVersion,
				Section:           group.section,
				Source:            homebrewSource,
				Arch:              arch,
			})
		}
	}
	return packages, nil
}

func (pm *MacOSPackageManager) refreshHomebrewUpdates() error {
	pm.brewUpdates = nil
	pm.brewScanFailed = false
	var firstError error
	for _, brew := range homebrewInstallations {
		if brew.arch == "arm64" && runtime.GOARCH != "arm64" {
			continue
		}
		offers, err := brew.outdated()
		if err != nil {
			pm.brewScanFailed = true
			if firstError == nil {
				firstError = fmt.Errorf("Homebrew %s: %w", brew.arch, err)
			}
			continue
		}
		pm.brewUpdates = append(pm.brewUpdates, offers...)
	}
	return firstError
}

func (pm *MacOSPackageManager) UpdatePackage(name string) error {
	target := strings.SplitN(name, "/", 4)
	if len(target) != 4 || target[0] != "brew" ||
		(target[2] != "formula" && target[2] != "cask") || !homebrewPackageToken.MatchString(target[3]) {
		return errMacOSReadOnly
	}
	for _, brew := range homebrewInstallations {
		if brew.arch == target[1] && (brew.arch != "arm64" || runtime.GOARCH == "arm64") {
			return pm.upgradeHomebrew(brew, target[2], target[3], name)
		}
	}
	return errors.New("unsupported Homebrew architecture")
}

func (pm *MacOSPackageManager) upgradeHomebrew(brew homebrewInstallation, kind, token, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	cmd, err := brew.command(ctx, "upgrade", "--"+kind, "--", token)
	if err != nil {
		return err
	}
	pm.inventory = nil
	pm.brewChanged = true
	if out, err := cmd.CombinedOutput(); err != nil {
		return homebrewCommandError(ctx, "upgrade", out, err)
	}
	offers, err := brew.outdated()
	if err != nil {
		return fmt.Errorf("verifying Homebrew upgrade: %w", err)
	}
	for _, offer := range offers {
		if offer.Name == name {
			return errors.New("Homebrew still reports this package as outdated")
		}
	}
	return nil
}

func homebrewCommandError(ctx context.Context, operation string, output []byte, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("brew %s: %w", operation, ctx.Err())
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) != 0 {
		output = exit.Stderr
	}
	if len(output) > 2048 {
		output = output[len(output)-2048:]
	}
	if detail := strings.ToValidUTF8(strings.TrimSpace(string(output)), ""); detail != "" {
		return fmt.Errorf("brew %s: %w: %s", operation, err, detail)
	}
	return fmt.Errorf("brew %s: %w", operation, err)
}
