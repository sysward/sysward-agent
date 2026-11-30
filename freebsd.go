package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

type FreeBSDPackageManager struct {
	inventory []InstalledPackage
	updates   []OsPackage
}

var freeBSDUpgradeLine = regexp.MustCompile(`^[[:space:]]+([^[:space:]]+): ([^[:space:]]+) -> ([^[:space:]]+)`)

func (pm *FreeBSDPackageManager) UpdatePackageLists() error {
	pm.inventory = nil
	pm.updates = nil
	return runPackageCommand("/usr/local/sbin/pkg", "update")
}

func (pm *FreeBSDPackageManager) UpdatePackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	return runPackageCommand("/usr/local/sbin/pkg", "upgrade", "-y", "--", name)
}

func (pm *FreeBSDPackageManager) HoldPackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	return runPackageCommand("/usr/local/sbin/pkg", "lock", "-y", "--", name)
}

func (pm *FreeBSDPackageManager) UnholdPackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	return runPackageCommand("/usr/local/sbin/pkg", "unlock", "-y", "--", name)
}

func (pm *FreeBSDPackageManager) BuildInstalledInventory() []InstalledPackage {
	if pm.inventory != nil {
		return pm.inventory
	}
	out, err := runner.Run("/usr/local/sbin/pkg", "query", "%n %v %o %q")
	if err != nil {
		logPackageError("pkg query", out, err)
		return nil
	}
	pm.inventory = []InstalledPackage{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 4 {
			pm.inventory = append(pm.inventory, InstalledPackage{Name: fields[0], Version: fields[1], Source: fields[2], Arch: fields[3]})
		}
	}
	return pm.inventory
}

func (pm *FreeBSDPackageManager) BuildInstalledPackageList() []string {
	return installedPackageNames(pm.BuildInstalledInventory())
}

func (pm *FreeBSDPackageManager) BuildPackageList() []OsPackage {
	if pm.updates != nil {
		return pm.updates
	}
	out, err := runner.Run("/usr/local/sbin/pkg", "upgrade", "-nU")
	if err != nil {
		logPackageError("pkg upgrade -nU", out, err)
		return nil
	}
	pm.updates = []OsPackage{}
	installed := make(map[string]InstalledPackage)
	for _, pkg := range pm.BuildInstalledInventory() {
		installed[pkg.Name] = pkg
	}
	inUpgrades := false
	for _, line := range strings.Split(out, "\n") {
		if len(line) > 0 && line[0] != '\t' && line[0] != ' ' {
			inUpgrades = line == "Installed packages to be UPGRADED:"
		}
		if !inUpgrades {
			continue
		}
		match := freeBSDUpgradeLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		pkg, ok := installed[match[1]]
		if !ok || pkg.Version != match[2] {
			continue
		}
		pm.updates = append(pm.updates, OsPackage{
			Name: pkg.Name, Current_version: pkg.Version, Candidate_version: match[3],
			InstalledEVR: pkg.Version, Source: pkg.Source, Arch: pkg.Arch,
		})
	}
	if len(pm.updates) > 0 {
		// pkg audit exits 1 when it finds vulnerable packages. Quiet output
		// contains exactly one name-version per affected installed package.
		audit, err := runner.Run("/usr/local/sbin/pkg", "audit", "-Fq")
		if exitErr, ok := err.(*exec.ExitError); err == nil || (ok && exitErr.ExitCode() == 1) {
			affected := make(map[string]bool)
			for _, line := range strings.Split(audit, "\n") {
				affected[strings.TrimSpace(line)] = true
			}
			for i := range pm.updates {
				update := &pm.updates[i]
				if affected[update.Name+"-"+update.Current_version] {
					_, err := runner.Run("/usr/local/sbin/pkg", "audit", "-q", "--", update.Name+"-"+update.Candidate_version)
					update.Security = err == nil
				}
			}
		} else {
			logPackageError("pkg audit", audit, err)
		}
	}
	return pm.updates
}

func (pm *FreeBSDPackageManager) UpdateCounts() Updates {
	return countPackageUpdates(pm.BuildPackageList())
}

func (pm *FreeBSDPackageManager) GetSourcesList() []Source {
	out, err := runner.Run("/usr/local/sbin/pkg", "-vv")
	if err != nil {
		logPackageError("pkg -vv", out, err)
		return nil
	}
	sources := []Source{}
	repositories := false
	var sourceURL string
	var enabled bool
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "Repositories:" {
			repositories = true
			continue
		}
		if !repositories {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		key, value := parts[0], ""
		if len(parts) == 2 {
			value = parts[1]
		}
		value = strings.Trim(strings.TrimSpace(value), `",`)
		switch strings.TrimSpace(key) {
		case "url":
			sourceURL = value
		case "enabled":
			enabled = value == "yes" || value == "true"
		case "}", "},":
			if enabled && sourceURL != "" {
				sources = append(sources, Source{Url: sourceURL})
			}
			sourceURL, enabled = "", false
		}
	}
	return sources
}

func (pm *FreeBSDPackageManager) GetChangelog(string) string {
	return ""
}

func bootstrapFreeBSDPkg() error {
	if !fileReader.FileExists("/usr/local/sbin/pkg") {
		if err := runPackageCommand("/usr/sbin/pkg", "bootstrap", "-y"); err != nil {
			return fmt.Errorf("bootstrap FreeBSD package manager: %w", err)
		}
	}
	return nil
}
