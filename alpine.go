package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const alpineHoldPrefix = ".sysward-hold-"

type AlpinePackageManager struct {
	inventory []InstalledPackage
	updates   []OsPackage
}

var alpineUpgradeLine = regexp.MustCompile(`^\( *[0-9]+/ *[0-9]+\) Upgrading ([^[:space:]@]+)(?:@[^[:space:]]+)? \(([^[:space:]]+) -> ([^[:space:]]+)\)`)
var alpineSecDBRepository = regexp.MustCompile(`/(v[0-9]+\.[0-9]+|edge)/(main|community)/?$`)

func (pm *AlpinePackageManager) UpdatePackageLists() error {
	pm.inventory = nil
	pm.updates = nil
	return runPackageCommand("apk", "update")
}

func (pm *AlpinePackageManager) UpdatePackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	inventory := pm.BuildInstalledInventory()
	for _, pkg := range inventory {
		if pkg.Name != name {
			continue
		}
		// Some subpackages, such as Python bytecode, require the exact
		// version of their parent package. Let apk solve the whole origin.
		args := []string{"upgrade", "--", name}
		for _, related := range inventory {
			if pkg.Source != "" && related.Source == pkg.Source && related.Name != name {
				args = append(args, related.Name)
			}
		}
		err := runPackageCommand("apk", args...)
		pm.inventory = nil
		pm.updates = nil
		return err
	}
	return fmt.Errorf("package %q is not installed", name)
}

func (pm *AlpinePackageManager) HoldPackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	for _, pkg := range pm.BuildInstalledInventory() {
		if pkg.Name == name {
			// Keep the version constraint separate from the operator's entry
			// in /etc/apk/world. Deleting this virtual package removes only
			// the SysWard constraint.
			return runPackageCommand("apk", "add", "--virtual", alpineHoldPrefix+name, name+"="+pkg.Version)
		}
	}
	return fmt.Errorf("package %q is not installed", name)
}

func (pm *AlpinePackageManager) UnholdPackage(name string) error {
	if err := validatePackageName(name); err != nil {
		return err
	}
	return runPackageCommand("apk", "del", "--", alpineHoldPrefix+name)
}

func (pm *AlpinePackageManager) BuildInstalledInventory() []InstalledPackage {
	if pm.inventory == nil {
		out, err := fileReader.ReadFile("/lib/apk/db/installed")
		if err != nil {
			logPackageError("read APK installed database", "", err)
			return nil
		}
		pm.inventory = parseAPKInventory(string(out))
	}
	return pm.inventory
}

func parseAPKInventory(content string) []InstalledPackage {
	packages := []InstalledPackage{}
	for _, record := range strings.Split(content, "\n\n") {
		var pkg InstalledPackage
		for _, line := range strings.Split(record, "\n") {
			if len(line) < 3 || line[1] != ':' {
				continue
			}
			switch line[0] {
			case 'P':
				pkg.Name = line[2:]
			case 'V':
				pkg.Version = line[2:]
			case 'o':
				pkg.Source = line[2:]
			case 'A':
				pkg.Arch = line[2:]
			}
		}
		if pkg.Name != "" && pkg.Version != "" && !strings.HasPrefix(pkg.Name, alpineHoldPrefix) {
			packages = append(packages, pkg)
		}
	}
	return packages
}

func (pm *AlpinePackageManager) BuildInstalledPackageList() []string {
	return installedPackageNames(pm.BuildInstalledInventory())
}

func (pm *AlpinePackageManager) BuildPackageList() []OsPackage {
	if pm.updates != nil {
		return pm.updates
	}
	out, err := runner.Run("apk", "upgrade", "--simulate")
	if err != nil {
		logPackageError("apk upgrade --simulate", out, err)
		return nil
	}
	installed := make(map[string]InstalledPackage)
	for _, pkg := range pm.BuildInstalledInventory() {
		installed[pkg.Name] = pkg
	}
	pm.updates = []OsPackage{}
	for _, line := range strings.Split(out, "\n") {
		match := alpineUpgradeLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		pkg := installed[match[1]]
		pm.updates = append(pm.updates, OsPackage{
			Name: match[1], Current_version: match[2], Candidate_version: match[3],
			InstalledEVR: match[2], Source: pkg.Source, Arch: pkg.Arch,
		})
	}
	if len(pm.updates) > 0 {
		markAlpineSecurityUpdates(pm.updates, pm.GetSourcesList())
	}
	return pm.updates
}

func (pm *AlpinePackageManager) UpdateCounts() Updates {
	return countPackageUpdates(pm.BuildPackageList())
}

func (pm *AlpinePackageManager) GetSourcesList() []Source {
	files := []string{"/etc/apk/repositories"}
	if entries, err := os.ReadDir("/etc/apk/repositories.d"); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".list") {
				files = append(files, "/etc/apk/repositories.d/"+entry.Name())
			}
		}
	}
	sources := []Source{}
	for _, file := range files {
		data, err := fileReader.ReadFile(file)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			for _, field := range strings.Fields(line) {
				if strings.HasPrefix(field, "#") {
					break
				}
				if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") {
					sources = append(sources, Source{Url: field})
				}
			}
		}
	}
	return sources
}

func (pm *AlpinePackageManager) GetChangelog(string) string {
	return ""
}

func markAlpineSecurityUpdates(updates []OsPackage, sources []Source) {
	client := &http.Client{Timeout: 10 * time.Second}
	seen := map[string]bool{}
	for _, source := range sources {
		repo := alpineSecDBRepository.FindStringSubmatch(source.Url)
		if repo == nil {
			continue
		}
		url := "https://secdb.alpinelinux.org/" + repo[1] + "/" + repo[2] + ".json"
		if seen[url] {
			continue
		}
		seen[url] = true
		fixes, err := alpineSecurityFixes(client, url)
		if err != nil {
			logPackageError("read Alpine security database", url, err)
			continue
		}
		for i := range updates {
			update := &updates[i]
			for fixed := range fixes[update.Source] {
				if fixed != "0" && alpineVersionLess(update.Current_version, fixed) && alpineVersionAtLeast(update.Candidate_version, fixed) {
					update.Security = true
					break
				}
			}
		}
	}
}

func alpineVersionLess(current, target string) bool {
	out, _ := runner.Run("apk", "version", "-t", current, target)
	// apk version -t prints the comparison even on versions of apk that
	// return a nonzero status for an unequal comparison.
	return strings.TrimSpace(out) == "<"
}

func alpineVersionAtLeast(current, target string) bool {
	out, _ := runner.Run("apk", "version", "-t", current, target)
	comparison := strings.TrimSpace(out)
	return comparison == "=" || comparison == ">"
}

func alpineSecurityFixes(client *http.Client, url string) (map[string]map[string][]string, error) {
	response, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %s", response.Status)
	}
	var database struct {
		Packages []struct {
			Package struct {
				Name  string              `json:"name"`
				Fixes map[string][]string `json:"secfixes"`
			} `json:"pkg"`
		} `json:"packages"`
	}
	if err := json.NewDecoder(response.Body).Decode(&database); err != nil {
		return nil, err
	}
	fixes := make(map[string]map[string][]string, len(database.Packages))
	for _, item := range database.Packages {
		fixes[item.Package.Name] = item.Package.Fixes
	}
	return fixes, nil
}
