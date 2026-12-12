package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"

	"github.com/sysward/sysward-agent/logging"
)

// zypperRebootNeeded is ZYPPER_EXIT_INF_REBOOT_NEEDED.
const zypperRebootNeeded = 102

// exitCode is the exit status a command ended with, 0 for no error and -1
// when the command did not run. A variable so that tests can say what a
// command "exited" with.
var exitCode = func(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

func rebootRequired() bool {
	if agent.linux == "debian" {
		return fileReader.FileExists("/var/run/reboot-required") || fileReader.FileExists("/var/run/reboot-required.pkgs")
	}
	if agent.linux == "centos" {
		out, _ := runner.Run("needs-restarting", "-r")
		return strings.Contains(out, "Reboot is required")
	}
	if agent.linux == "suse" {
		// "zypper needs-rebooting" exits with 102 when the kernel or a core
		// library was updated since the last boot. "zypper ps -s", which this
		// used to read, says that some process uses a deleted file, which is
		// true after most library updates and is no reason to restart a host.
		_, err := runner.Run("zypper", "needs-rebooting")
		return exitCode(err) == zypperRebootNeeded
	}
	if agent.linux == "freebsd" {
		installed, installedErr := runner.Run("freebsd-version", "-k")
		running, runningErr := runner.Run("freebsd-version", "-r")
		return installedErr == nil && runningErr == nil && strings.TrimSpace(installed) != strings.TrimSpace(running)
	}
	return false
}

func getSystemUID() string {
	if fileReader.FileExists("/opt/sysward/bin/uid") {
		readUID, err := fileReader.ReadFile("/opt/sysward/bin/uid")
		if err != nil {
			logging.LogMsg(fmt.Sprintf("Error reading UID file: %s", err))
		} else {
			return string(readUID)
		}
	}
	interface_list, _ := net.Interfaces()
	var uuid []string

	for _, ifdev := range interface_list {
		addToList := true
		for _, s := range uuid {
			if strings.Contains(ifdev.Name, "dummy") {
				addToList = false
				continue
			}
			if os.Getenv("DEBUG") == "true" {
				logging.LogMsg("Name: " + ifdev.Name + " <-> HWADDR: " + ifdev.HardwareAddr.String())
			}
			if s == ifdev.HardwareAddr.String() {
				addToList = false
			}
		}
		if addToList {
			uuid = append(uuid, ifdev.HardwareAddr.String())
		}
	}

	uid := strings.Join(uuid, ".")
	if os.Getenv("DEBUG") == "true" {
		logging.LogMsg("UID: " + uid)
	}
	trimmedUID := strings.TrimSpace(string(uid))
	fw := SyswardFileWriter{}
	os.Create("/opt/sysward/bin/uid")
	fw.AppendToFile("/opt/sysward/bin/uid", trimmedUID)
	return trimmedUID
}

func checkPreReqs() {
	if agent.linux == "debian" {
		//if !fileReader.FileExists("/usr/lib/update-notifier/apt-check") {
		//	fmt.Println("update notifier not found, installing")
		//	_, err := runner.Run("apt-get", "update")
		//	out, err := runner.Run("apt-get", "install", "update-notifier", "-y")
		//	if err != nil {
		//		panic(err)
		//	}
		//	logging.LogMsg(out)
		//}

	} else if agent.linux == "centos" {
		if !fileReader.FileExists("/usr/bin/dnf") {
			fmt.Println("dnf not found, installing")

			release, err := fileReader.ReadFile("/etc/os-release")
			if err != nil {
				logging.LogMsg("Error reading /etc/os-release: " + err.Error())
			}

			if !strings.Contains(string(release), "Amazon Linux") {
				out, err := runner.Run("yum", "install", "-y", "dnf")
				if err != nil {
					panic(err)
				}
				logging.LogMsg(out)
			} else {
				logging.LogMsg("Skipping dnf install, using amazon linux")
			}
		}

		if !fileReader.FileExists("/usr/bin/needs-restarting") {
			fmt.Println("needs-restarting not found, installing")
			out, err := runner.Run("yum", "install", "-y", "yum-utils")
			if err != nil {
				panic(err)
			}
			logging.LogMsg(out)
		}

		if !fileReader.FileExists("/usr/bin/wget") {
			fmt.Println("wget not found, installing")
			out, err := runner.Run("yum", "install", "-y", "wget")
			if err != nil {
				panic(err)
			}
			logging.LogMsg(out)
		}

		if !fileReader.FileExists("/etc/yum/pluginconf.d/versionlock.conf") {
			fmt.Println("yum-plugin-versionlock.noarch not found, installing")
			out, err := runner.Run("yum", "install", "-y", "yum-plugin-versionlock.noarch")
			if err != nil {
				if strings.ContainsAny(out, "Unable to find a match: yum-plugin-versionlock.noarch") {
					var err2 error
					out, err2 = runner.Run("yum", "install", "-y", "python3-dnf-plugin-versionlock")
					if err2 != nil {
						panic(err)
					}
				} else {
					panic(err)
				}
			}
			logging.LogMsg(out)
		}

	}
}

func verifyRoot() string {
	// cant use user.Current() because we're cross compiling and no cgo
	usr, err := runner.Run("whoami")
	if err != nil {
		panic(fmt.Sprintf("Return: %s | Error: %s", usr, err))
	}

	user := strings.TrimSpace(string(usr))
	if user != "root" {
		panic("SysWard agent must be run as root or as sudo.")
	}
	logging.LogMsg("root verified")
	return user
}

func getOsInformation() OperatingSystem {
	osInfo := systemRelease()
	hostname, _ := os.Hostname()

	cpu_information := CPUInformation{getCPUName(), runtime.NumCPU()}
	memory_information := MemoryInformation{getTotalMemory()}
	return OperatingSystem{
		Name:              osInfo["NAME"],
		UID:               getSystemUID(),
		Version:           osInfo["VERSION_ID"],
		ID:                strings.ToLower(osInfo["ID"]),
		IDLike:            osInfo["ID_LIKE"],
		Interfaces:        getInterfaceInformation(),
		Hostname:          hostname,
		CPUInformation:    cpu_information,
		MemoryInformation: memory_information,
	}
}

func systemRelease() map[string]string {
	switch agent.linux {
	case "macos":
		return macOSRelease()
	case "freebsd":
		version, err := runner.Run("freebsd-version", "-u")
		if err != nil {
			version, _ = runner.Run("uname", "-r")
		}
		return map[string]string{"NAME": "FreeBSD", "ID": "freebsd", "VERSION_ID": strings.TrimSpace(version)}
	case "openbsd":
		version, _ := runner.Run("uname", "-r")
		return map[string]string{"NAME": "OpenBSD", "ID": "openbsd", "VERSION_ID": strings.TrimSpace(version)}
	}
	osRelease, err := fileReader.ReadFile("/etc/os-release")
	if err != nil {
		panic(err)
	}
	return parseOsRelease(string(osRelease))
}

// parseOsRelease parses /etc/os-release style KEY=value lines. Blank lines and
// comments are skipped, the key/value split happens on the first '=', and a
// single pair of surrounding double or single quotes is stripped.
func parseOsRelease(content string) map[string]string {
	osInfo := map[string]string{}
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if len(line) == 0 || strings.HasPrefix(line, "#") {
			continue
		}
		idx := strings.Index(line, "=")
		if idx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		osInfo[key] = value
	}
	return osInfo
}

func getTotalMemory() string {
	if agent.linux == "freebsd" || agent.linux == "openbsd" || agent.linux == "macos" {
		key := "hw.physmem"
		if agent.linux == "macos" {
			key = "hw.memsize"
		}
		out, err := runner.Run("sysctl", "-n", key)
		if bytes, parseErr := strconv.ParseUint(strings.TrimSpace(out), 10, 64); err == nil && parseErr == nil {
			return fmt.Sprintf("%d kB", bytes/1024)
		}
		return "0"
	}
	out, _ := runner.Run("grep", "MemTotal", "/proc/meminfo")
	t := strings.Split(out, ":")
	if len(t) < 2 {
		return "0"
	}
	x := strings.TrimSpace(t[1])
	return x
}

func getCPUName() string {
	if agent.linux == "macos" {
		if out, err := runner.Run("/usr/sbin/sysctl", "-n", "machdep.cpu.brand_string"); err == nil {
			return strings.TrimSpace(out)
		}
		return "Unknown"
	}
	if agent.linux == "freebsd" || agent.linux == "openbsd" {
		if out, err := runner.Run("sysctl", "-n", "hw.model"); err == nil {
			return strings.TrimSpace(out)
		}
		return "Unknown"
	}
	out, _ := runner.Run("grep", "name", "/proc/cpuinfo")
	t := strings.Split(out, ":")
	if len(t) < 2 {
		return "Unknown"
	}
	return strings.TrimSpace(t[1])
}

func getInterfaceInformation() []Interface {
	interface_list, _ := net.Interfaces()

	iflist := make([]Interface, len(interface_list))
	for index, ifdev := range interface_list {
		ips, _ := ifdev.Addrs()
		// skip interfaces that are from docker
		if strings.Contains(ifdev.Name, "veth") {
			logging.LogMsg(fmt.Sprintf("Skipping: %+v", ifdev))
			continue
		}
		ip_list := make([]string, len(ips))
		for c, ip := range ips {
			ip_list[c] = ip.String()
		}
		iflist[index] = Interface{ifdev.Name, ip_list, ifdev.HardwareAddr.String()}
	}
	return iflist
}
