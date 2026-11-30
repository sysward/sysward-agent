package main

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/sysward/sysward-agent/logging"
)

// Accept literal package names only. Options and package-manager patterns
// would let a job act on packages other than the one displayed in SysWard.
var literalPackageName = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.+-]*$`)

func validatePackageName(name string) error {
	if !literalPackageName.MatchString(name) {
		return fmt.Errorf("invalid package name %q", name)
	}
	return nil
}

func runPackageCommand(command string, args ...string) error {
	out, err := runner.Run(command, args...)
	if err != nil {
		return fmt.Errorf("%s: %w: %s", command, err, strings.TrimSpace(out))
	}
	return nil
}

func logPackageError(command, output string, err error) {
	logging.LogMsg(fmt.Sprintf("%s: %v: %s", command, err, strings.TrimSpace(output)))
}

func installedPackageNames(inventory []InstalledPackage) []string {
	names := make([]string, 0, len(inventory))
	for _, pkg := range inventory {
		names = append(names, pkg.Name)
	}
	return names
}

func countPackageUpdates(packages []OsPackage) Updates {
	var counts Updates
	for _, pkg := range packages {
		if pkg.Security {
			counts.Security++
		} else {
			counts.Regular++
		}
	}
	return counts
}
