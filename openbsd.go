package main

import (
	"fmt"
	"regexp"
	"runtime"
	"strings"
)

type OpenBSDPackageManager struct {
	inventory []InstalledPackage
	fullNames map[string]string
	updates   []OsPackage
}

var openBSDPackageName = regexp.MustCompile(`^(.+?)-([0-9][^-]*)(?:-(.+))?$`)
var openBSDUpdatedPackage = regexp.MustCompile(`^Adding (?:[^[:space:]:]+:)?([^[:space:]]+?)->[^[:space:]]+\(pretending\)\s*$`)
var openBSDUpdateLine = regexp.MustCompile(`^Update candidates: ([^[:space:]]+) -> ([^[:space:]]+)(?: +\([0-9]+ to go\))?\s*$`)

func (pm *OpenBSDPackageManager) UpdatePackageLists() error {
	// pkg_add queries the configured mirror directly during its dry run.
	pm.inventory = nil
	pm.fullNames = nil
	pm.updates = nil
	return nil
}

func (pm *OpenBSDPackageManager) UpdatePackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	pm.BuildInstalledInventory()
	fullName, ok := pm.fullNames[name]
	if !ok {
		return fmt.Errorf("package %q is not installed", name)
	}
	if err := runPackageCommand("/usr/sbin/pkg_add", "-u", "--", fullName); err != nil {
		return err
	}
	pm.inventory = nil
	pm.fullNames = nil
	pm.updates = nil
	return nil
}

func (pm *OpenBSDPackageManager) HoldPackage(string) error {
	return fmt.Errorf("OpenBSD pkg_add does not support package holds")
}

func (pm *OpenBSDPackageManager) UnholdPackage(string) error {
	return fmt.Errorf("OpenBSD pkg_add does not support package holds")
}

func splitOpenBSDPackage(fullName string) (name, version string) {
	match := openBSDPackageName.FindStringSubmatch(fullName)
	if match == nil {
		return "", ""
	}
	name, version = match[1], match[2]
	if match[3] != "" {
		name += "--" + match[3]
	}
	return name, version
}

func (pm *OpenBSDPackageManager) BuildInstalledInventory() []InstalledPackage {
	if pm.inventory != nil {
		return pm.inventory
	}
	out, err := runner.Run("/usr/sbin/pkg_info", "-qa")
	if err != nil {
		logPackageError("pkg_info -qa", out, err)
		return nil
	}
	pm.inventory = []InstalledPackage{}
	pm.fullNames = map[string]string{}
	for _, fullName := range strings.Fields(out) {
		name, version := splitOpenBSDPackage(fullName)
		if name != "" {
			pm.inventory = append(pm.inventory, InstalledPackage{Name: name, Version: version, Arch: runtime.GOARCH})
			pm.fullNames[name] = fullName
		}
	}
	return pm.inventory
}

func (pm *OpenBSDPackageManager) BuildInstalledPackageList() []string {
	return installedPackageNames(pm.BuildInstalledInventory())
}

func (pm *OpenBSDPackageManager) BuildPackageList() []OsPackage {
	if pm.updates != nil {
		return pm.updates
	}
	out, err := runner.Run("/usr/sbin/pkg_add", "-unv")
	if err != nil {
		logPackageError("pkg_add -unv", out, err)
		return nil
	}
	pm.BuildInstalledInventory()
	pm.updates = []OsPackage{}
	lines := strings.Split(out, "\n")
	selected := map[string]bool{}
	for _, line := range lines {
		if match := openBSDUpdatedPackage.FindStringSubmatch(line); match != nil {
			selected[match[1]] = true
		}
	}
	for _, line := range lines {
		match := openBSDUpdateLine.FindStringSubmatch(line)
		if match == nil || !selected[match[1]] {
			continue
		}
		delete(selected, match[1])
		name, current := splitOpenBSDPackage(match[1])
		candidateName, candidate := splitOpenBSDPackage(match[2])
		if pm.fullNames[name] != match[1] || candidateName != name || candidate == current {
			continue
		}
		pm.updates = append(pm.updates, OsPackage{
			Name: name, Current_version: current, Candidate_version: candidate,
			InstalledEVR: current, Arch: runtime.GOARCH,
		})
	}
	return pm.updates
}

func (pm *OpenBSDPackageManager) UpdateCounts() Updates {
	return countPackageUpdates(pm.BuildPackageList())
}

func (pm *OpenBSDPackageManager) GetSourcesList() []Source {
	data, err := fileReader.ReadFile("/etc/installurl")
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			return []Source{{Url: line}}
		}
	}
	return nil
}

func (pm *OpenBSDPackageManager) GetChangelog(string) string {
	return ""
}
