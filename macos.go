package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type MacOSPackageManager struct {
	inventory       []InstalledPackage
	updates         []OsPackage
	appleScanFailed bool
	brewUpdates     []OsPackage
	brewScanFailed  bool
	brewChanged     bool
}

var errMacOSReadOnly = errors.New("only Homebrew packages can use macOS package jobs")

func (*MacOSPackageManager) HoldPackage(string) error   { return errMacOSReadOnly }
func (*MacOSPackageManager) UnholdPackage(string) error { return errMacOSReadOnly }
func (*MacOSPackageManager) GetSourcesList() []Source   { return nil }
func (*MacOSPackageManager) GetChangelog(string) string { return "" }

func macOSRelease() map[string]string {
	version := "Unknown"
	out, err := runner.Run("/usr/bin/sw_vers")
	if err == nil {
		if reported := macOSField(out, "ProductVersion"); reported != "" {
			version = reported
			if build := macOSField(out, "BuildVersion"); build != "" {
				version += " (" + build + ")"
			}
		}
	}
	return map[string]string{"NAME": "macOS", "ID": "macos", "VERSION_ID": version}
}

func macOSField(output, field string) string {
	for _, line := range strings.Split(output, "\n") {
		parts := strings.SplitN(line, ":", 2)
		if len(parts) == 2 && parts[0] == field {
			return strings.TrimSpace(parts[1])
		}
	}
	return ""
}

func (pm *MacOSPackageManager) BuildInstalledInventory() []InstalledPackage {
	if pm.inventory != nil {
		return pm.inventory
	}
	pm.inventory = []InstalledPackage{}
	out, err := runner.Run("/usr/sbin/pkgutil", "--pkgs")
	if err != nil {
		logPackageError("pkgutil --pkgs", out, err)
	} else {
		for _, id := range strings.Fields(out) {
			info, err := runner.Run("/usr/sbin/pkgutil", "--pkg-info", id)
			if err != nil {
				logPackageError("pkgutil --pkg-info", info, err)
				continue
			}
			if version := macOSField(info, "version"); version != "" {
				pm.inventory = append(pm.inventory, InstalledPackage{Name: id, Version: version, Source: "pkgutil"})
			}
		}
	}
	pm.inventory = append(pm.inventory, homebrewInventory("/opt/homebrew", "arm64")...)
	pm.inventory = append(pm.inventory, homebrewInventory("/usr/local", "amd64")...)
	return pm.inventory
}

// Read Homebrew's installation records without running the user's brew as root.
func homebrewInventory(prefix, arch string) []InstalledPackage {
	var inventory []InstalledPackage
	for _, kind := range []struct{ directory, name, versions, receipt string }{
		{"Cellar", "formula", "", "INSTALL_RECEIPT.json"},
		{"Caskroom", "cask", ".metadata", ""},
	} {
		root := filepath.Join(prefix, kind.directory)
		packages, _ := os.ReadDir(root)
		for _, pkg := range packages {
			if !pkg.IsDir() || strings.HasPrefix(pkg.Name(), ".") {
				continue
			}
			versionRoot := filepath.Join(root, pkg.Name(), kind.versions)
			entries, _ := os.ReadDir(versionRoot)
			for _, entry := range entries {
				if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
					continue
				}
				if kind.receipt != "" {
					info, err := os.Lstat(filepath.Join(versionRoot, entry.Name(), kind.receipt))
					if err != nil || !info.Mode().IsRegular() {
						continue
					}
				}
				inventory = append(inventory, InstalledPackage{
					Name: "brew/" + kind.name + "/" + pkg.Name(), Version: entry.Name(), Source: "homebrew", Arch: arch,
				})
			}
		}
	}
	return inventory
}

func (pm *MacOSPackageManager) BuildInstalledPackageList() []string {
	names := installedPackageNames(pm.BuildInstalledInventory())
	seen := make(map[string]bool, len(names))
	unique := names[:0]
	for _, name := range names {
		if !seen[name] {
			unique = append(unique, name)
			seen[name] = true
		}
	}
	return unique
}

func (pm *MacOSPackageManager) UpdatePackageLists() error {
	pm.inventory = nil
	pm.updates = nil
	pm.brewChanged = false
	updates, appleErr := scanAppleUpdates()
	pm.updates, pm.appleScanFailed = updates, appleErr != nil
	brewErr := pm.refreshHomebrewUpdates()
	if appleErr != nil && brewErr != nil {
		return fmt.Errorf("%v; %w", appleErr, brewErr)
	}
	if appleErr != nil {
		return appleErr
	}
	return brewErr
}

func scanAppleUpdates() ([]OsPackage, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/softwareupdate", "--list")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("softwareupdate --list: %w", ctx.Err())
		}
		return nil, fmt.Errorf("softwareupdate --list: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return parseAppleUpdates(string(out))
}

var appleUpdateVersion = regexp.MustCompile(`, Version: ([^,]+),`)

func parseAppleUpdates(output string) ([]OsPackage, error) {
	updates := []OsPackage{}
	var label string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "* Label: ") {
			if label != "" {
				return nil, fmt.Errorf("softwareupdate has no version for %q", label)
			}
			label = strings.TrimPrefix(line, "* Label: ")
		} else if label != "" && strings.HasPrefix(line, "Title: ") {
			match := appleUpdateVersion.FindStringSubmatch(line)
			if match == nil || strings.TrimSpace(match[1]) == "" {
				return nil, fmt.Errorf("softwareupdate has no version for %q", label)
			}
			section := "Apple software"
			if strings.HasPrefix(label, "macOS ") {
				section = "macOS"
			}
			updates = append(updates, OsPackage{
				Name: label, Candidate_version: strings.TrimSpace(match[1]), Section: section, Source: "softwareupdate",
			})
			label = ""
		}
	}
	if label != "" {
		return nil, fmt.Errorf("softwareupdate has no version for %q", label)
	}
	if len(updates) == 0 && !strings.Contains(output, "No new software available.") {
		return nil, errors.New("softwareupdate returned neither updates nor an up-to-date result")
	}
	return updates, nil
}

func (pm *MacOSPackageManager) BuildPackageList() []OsPackage {
	return append(pm.updates, pm.brewUpdates...)
}

func (pm *MacOSPackageManager) UpdateCounts() Updates {
	return countPackageUpdates(pm.BuildPackageList())
}
