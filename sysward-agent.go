package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"io/ioutil"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	//	"./debian"
	"math/rand"

	"github.com/sysward/sysward-agent/logging"
)

type Agent struct {
	queryCrypto    func(string, ...string) string
	observation    jobObservation
	runner         Runner
	fileReader     SystemFileReader
	fileWriter     SystemFileWriter
	packageManager SystemPackageManager
	api            WebApi
	linux          string
}

func NewAgent() *Agent {
	agent = Agent{
		runner:      SyswardRunner{},
		fileReader:  SyswardFileReader{},
		fileWriter:  SyswardFileWriter{},
		api:         SyswardApi{httpClient: GetHttpClient(), observation: &agent.observation},
		queryCrypto: localCryptoQuery,
	}
	runner = agent.runner
	fileReader = agent.fileReader
	fileWriter = agent.fileWriter
	api = agent.api
	return &agent
}

var interval *time.Duration

func (a *Agent) Startup() {
	a.startup(runtime.GOOS)
}

func (a *Agent) startup(platform string) {
	a.preparePlatform(platform)
	a.applyConfig(NewConfig("config.json"))
}

func (a *Agent) applyConfig(settings ConfigSettings) {
	if settings.hosted() {
		settings.VerifyTLS = true
	}
	if settings.VerifyTLS {
		settings.Protocol = "https"
	}
	config = SyswardConfig{AgentConfig: settings}
	// NewAgent creates the API client before the agent reads config.json.
	// The first job request and inventory must use the configured policy too.
	a.api = SyswardApi{httpClient: GetHttpClient(), observation: &a.observation}
	api = a.api
}

func (a *Agent) preparePlatform(platform string) {
	verifyRoot()

	if platform == "darwin" {
		a.packageManager = &MacOSPackageManager{}
		a.linux = "macos"
	} else if platform == "freebsd" {
		if err := bootstrapFreeBSDPkg(); err != nil {
			panic(err)
		}
		a.packageManager = &FreeBSDPackageManager{}
		a.linux = "freebsd"
	} else if platform == "openbsd" {
		a.packageManager = &OpenBSDPackageManager{}
		a.linux = "openbsd"
	} else if fileReader.FileExists("/etc/apt") {
		a.packageManager = DebianPackageManager{}
		a.linux = "debian"
	} else if fileReader.FileExists("/usr/bin/yum") {
		a.packageManager = CentosPackageManager{}
		a.linux = "centos"

		release, err := a.fileReader.ReadFile("/etc/os-release")
		if err != nil {
			logging.LogMsg("Error reading /etc/os-release: " + err.Error())
		}
		if strings.Contains(string(release), "Amazon Linux") &&
			!fileReader.FileExists("/usr/bin/dnf") {
			a.packageManager = CentosPackageManager{ForceYum: true}
			logging.LogMsg("Using Amazon Linux, forcing yum")
		}

	} else if fileReader.FileExists("/usr/bin/zypper") {
		a.packageManager = ZypperPackageManager{}
		a.linux = "suse"
	} else if fileReader.FileExists("/usr/bin/pacman") {
		a.packageManager = ArchPackageManager{}
		a.linux = "arch"
	} else if fileReader.FileExists("/etc/alpine-release") {
		a.packageManager = &AlpinePackageManager{}
		a.linux = "alpine"
	}

	if a.packageManager == nil {
		panic("SysWard does not support this operating system or package manager")
	}
	packageManager = a.packageManager

	checkPreReqs()
	logging.LogMsg("pre-reqs verified")
}

var DefaultDialer = &net.Dialer{Timeout: 2 * time.Second, KeepAlive: 2 * time.Second}

func newHTTPClient(policy *tls.Config) http.Client {
	tr := &http.Transport{
		TLSClientConfig:     policy,
		Dial:                DefaultDialer.Dial,
		TLSHandshakeTimeout: 2 * time.Second,
	}
	if os.Getenv("HTTPS_PROXY") != "" {
		proxyUrl, _ := url.Parse(os.Getenv("HTTPS_PROXY"))
		tr.Proxy = http.ProxyURL(proxyUrl)
	}

	// Without a timeout a stalled connection blocks this run forever, and
	// CheckIfAgentIsRunning then refuses every later cron run: the host goes
	// silent until someone kills the process (seen while testing against a
	// server that accepted the connection and never answered).
	client := http.Client{Transport: tr, Timeout: httpTimeout}
	return client
}

// httpTimeout bounds every API call, including the check-in upload. The
// largest payload is a few hundred kilobytes.
const httpTimeout = 2 * time.Minute

func PingApi() {
	logging.LogMsg(fmt.Sprintf("pinging %s", time.Now()))
	client := GetHttpClient()
	data := url.Values{}
	data.Set("version", fmt.Sprintf("%d", CurrentVersion()))

	req, err := http.NewRequest("POST", config.agentPingUrl(), bytes.NewBufferString(data.Encode()))
	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal ping]: %s", withoutAddress(err)))
		return
	}
	req.Header.Add("X-Sysward-Uid", getSystemUID())
	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Add("Content-Length", strconv.Itoa(len(data.Encode())))

	// The address carries the API key in its query string, and the errors of
	// net/http quote the address: it does not go to the log.
	_, err = client.Do(req)
	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal ping]: %s", withoutAddress(err)))
	}
	logging.LogMsg(fmt.Sprintf("finished pinging %s", time.Now()))
}

func UnregisterAgent() error {
	logging.LogMsg(fmt.Sprintf("unregister %s", time.Now()))
	client := GetHttpClient()
	data := url.Values{}
	data.Set("version", fmt.Sprintf("%d", CurrentVersion()))

	req, err := http.NewRequest("POST", config.unregisterAgentUrl(), bytes.NewBufferString(data.Encode()))
	if err != nil {
		return err
	}
	uid := getSystemUID()
	query := req.URL.Query()
	query.Set("uid", uid)
	req.URL.RawQuery = query.Encode()
	req.Header.Add("X-Sysward-Uid", uid)
	req.Header.Add("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Add("Content-Length", strconv.Itoa(len(data.Encode())))

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("unregister returned %s", resp.Status)
	}
	logging.LogMsg(fmt.Sprintf("finished unregistering %s", time.Now()))
	return nil
}

func (a *Agent) Run() error {
	return a.run(runtime.GOOS, agentReleaseClient(), "/opt/sysward/bin/sysward")
}

func (a *Agent) run(platform string, releases *http.Client, destination string) error {
	// Replacing the file leaves this process running its original version.
	// Finish one normal cycle here. Only the scheduler starts the next one.
	sameRelease := checkForUpdate(platform, releases, destination)
	PingApi()

	logging.LogMsg("package list update - start")
	listError := packageManager.UpdatePackageLists()
	if listError != nil {
		logging.LogMsg(fmt.Sprintf("refreshing package lists: %v", listError))
	}

	logging.LogMsg("package list update - finish")
	PingApi()

	logging.LogMsg("checking jobs - start")

	a.observation = jobObservation{}
	jobs := getJobs(config.Config())

	runAllJobs(jobs)

	logging.LogMsg("checking jobs - finish")

	macOS, isMac := packageManager.(*MacOSPackageManager)
	if isMac && macOS.brewChanged {
		if err := macOS.refreshHomebrewUpdates(); err != nil {
			logging.LogMsg(fmt.Sprintf("refreshing Homebrew after jobs: %v", err))
		}
	}

	counts := packageManager.UpdateCounts()
	operatingSystem := getOsInformation()
	packages := packageManager.BuildPackageList()
	sources := packageManager.GetSourcesList()

	installedPackages := packageManager.BuildInstalledPackageList()
	installedInventory := packageManager.BuildInstalledInventory()

	inventory := cryptoInventory(a.queryCrypto, a.observation.transport)
	inventory.CertStatus = a.observation.certificateStatus()
	agentData := AgentData{
		Crypto:             &inventory,
		Packages:           packages,
		SystemUpdates:      counts,
		OperatingSystem:    operatingSystem,
		Sources:            sources,
		InstalledPackages:  installedPackages,
		InstalledInventory: inventoryToSend(installedInventory, time.Now(), installingAgent),
		RebootRequired:     rebootRequired(),
		Capabilities:       agentCapabilities(),
	}
	if isMac {
		agentData.MacOSUpdateMode = macOS.updateMode()
		agentData.AppleScanFailed = macOS.appleScanFailed
		agentData.HomebrewScanFailed = macOS.brewScanFailed
		// Older SysWard servers use a single flag to avoid converging an incomplete scan.
		agentData.PackageScanFailed = macOS.appleScanFailed || macOS.brewScanFailed
		if agentData.MacOSUpdateMode == "local" && !macOS.appleScanFailed {
			macOS.checkUpdateRequest()
		}
	}

	if len(hostname) > 0 {
		agentData.Hostname = hostname
	}

	if len(group) > 0 {
		agentData.Group = group
	}

	if len(customHostname) > 0 {
		agentData.CustomHostname = customHostname
	}

	err := api.CheckIn(agentData)
	if err != nil {
		logging.LogMsg(fmt.Sprintf("[fatal] %s", err))
	} else {
		markInventorySent(agentData.InstalledInventory, time.Now())
		if sameRelease {
			if err := installHostedBuild(platform, releases, destination); err != nil {
				logging.LogMsg("Keeping the compatible agent: " + withoutAddress(err))
			}
		}
	}
	logging.LogMsg("Agent finished")
	return err
}

func (a *Agent) InstallCron() {
	if a.linux == "alpine" || a.linux == "openbsd" {
		if err := installRootCrontab(); err != nil {
			logging.LogMsg(fmt.Sprintf("installing SysWard crontab: %v", err))
		}
		if a.linux == "alpine" && fileReader.FileExists("/sbin/openrc") {
			if err := runPackageCommand("rc-update", "add", "crond", "default"); err != nil {
				logging.LogMsg(err.Error())
			}
			if err := runPackageCommand("rc-service", "--ifstopped", "crond", "start"); err != nil {
				logging.LogMsg(err.Error())
			}
		}
		return
	}
	if !fileReader.FileExists("/etc/crontab") {
		if a.linux == "debian" {
			out, err := runner.Run("apt-get", "install", "cron", "-y")
			logging.LogMsg("+ installing cron package: " + string(out))
			if err != nil {
				logging.LogMsg("Error installing cron: " + err.Error())
			}
		} else if a.linux == "arch" {
			out, err := runner.Run("pacman", "-S", "cron", "--noconfirm")
			logging.LogMsg("+ installing cron package: " + string(out))
			if err != nil {
				logging.LogMsg("Error installing cron: " + err.Error())
			}
		}
		if err := os.WriteFile("/etc/crontab", []byte(""), 0644); err != nil {
			logging.LogMsg("Error creating crontab: " + err.Error())
		}
	}
	cronString := "*/5 * * * * root cd /opt/sysward/bin && ./sysward >> /dev/null\n"
	cronTab, _ := fileReader.ReadFile("/etc/crontab")
	if strings.Contains(string(cronTab), "bin && ./sysward") {
		logging.LogMsg("+ Cron already installed")
	} else {
		logging.LogMsg("+ CRON missing - installing")
		fileWriter.AppendToFile("/etc/crontab", cronString)
		logging.LogMsg("CRON installed.")
	}

	if fileReader.FileExists("/etc/init/sysward-agent.conf") {
		logging.LogMsg("+ Removing upstart config and converting to CRON job...")
		runner.Run("/sbin/stop", "sysward-agent")
		runner.Run("rm", "-rf", "/etc/init/sysward-agent.conf")
		logging.LogMsg("+ Upstart configs removed and service stopped.")
	}
}

func installRootCrontab() error {
	const entry = "*/5 * * * * cd /opt/sysward/bin && ./sysward >> /dev/null"
	// Both crontab implementations exit 1 when root has no user crontab.
	out, err := exec.Command("crontab", "-l").Output()
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 1 ||
			(!strings.Contains(string(exitErr.Stderr), "no crontab") &&
				!strings.Contains(string(exitErr.Stderr), "No such file")) {
			return fmt.Errorf("read root crontab: %w", err)
		}
	}
	if strings.Contains(string(out), "bin && ./sysward") {
		return nil
	}
	cmd := exec.Command("crontab", "-")
	cmd.Stdin = strings.NewReader(strings.TrimRight(string(out), "\n") + "\n" + entry + "\n")
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("write root crontab: %w: %s", err, output)
	}
	return nil
}

var (
	Version         string = "38"
	group           string
	customHostname  string
	hostname        string
	displayVersion  bool
	unregisterAgent bool
	installingAgent bool
	config          Config
	runner          Runner
	fileReader      SystemFileReader
	fileWriter      SystemFileWriter
	packageManager  SystemPackageManager
	api             WebApi
	agent           Agent
)

func CurrentVersion() int64 {
	i, err := strconv.ParseInt(Version, 10, 64)
	if err != nil {
		panic(err)
	}
	return i
}

func CheckScriptUpdates() {

}

func checkForUpdate(platform string, releases *http.Client, destination string) (sameRelease bool) {
	settings := config.Config()
	if os.Getenv("SKIP_UPDATES") == "true" || settings.SkipSelfUpdate {
		return
	}
	base, err := agentReleaseBase(settings.ReleaseURL)
	if err != nil {
		logging.LogMsg(err.Error())
		return
	}
	if platform == "darwin" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*httpTimeout)
		defer cancel()
		updated, same, err := updateMacOSAgentFor(runtime.GOARCH, ctx, releases, base, destination, CurrentVersion(), verifyMacOSAgent)
		if err != nil {
			logging.LogMsg(fmt.Sprintf("updating macOS agent: %v", err))
		} else if updated {
			logging.LogMsg("Agent updated. The next launchd run will start the new binary.")
		}
		return same
	}

	CheckScriptUpdates()

	version := CurrentVersion()
	resp, err := releases.Get(base.String() + "/version")
	if err != nil {
		logging.LogMsg(err.Error())
		return
	}

	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		logging.LogMsg("Unexpected agent version response: " + resp.Status)
		return
	}
	body, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		logging.LogMsg(err.Error())
		return
	}

	latestVersion, err := strconv.ParseInt(strings.TrimSpace(string(body)), 10, 64)
	if err != nil {
		logging.LogMsg(err.Error())
		return
	}

	architecture, err := runner.Run("uname", "-m")
	if err != nil {
		logging.LogMsg("Error getting architecture: " + err.Error())
		return
	}

	architecture = strings.TrimSpace(architecture)
	if platform == "freebsd" || platform == "openbsd" {
		architecture = platform + "_" + runtime.GOARCH
	}

	if latestVersion > version {
		logging.LogMsg(fmt.Sprintf("Current Version: %d", version))
		logging.LogMsg("Downloading latest version: " + string(body) + " | arch: " + architecture)
		if err := downloadAgentUpdate(releases, base.String()+"/sysward_"+architecture, destination, latestVersion); err != nil {
			logging.LogMsg(fmt.Sprintf("updating agent: %v", err))
			return
		}
		logging.LogMsg("Agent updated. The next scheduled run will start the new binary.")
	}
	return latestVersion == version
}

func downloadAgentUpdate(releases *http.Client, url, destination string, version int64) error {
	response, err := releases.Get(url)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned %s", response.Status)
	}
	binary, err := os.CreateTemp(filepath.Dir(destination), ".sysward-update-*")
	if err != nil {
		return err
	}
	defer os.Remove(binary.Name())
	defer binary.Close()
	size, err := io.Copy(binary, io.LimitReader(response.Body, agentBinaryLimit+1))
	if err != nil {
		return err
	}
	if size == 0 || size > agentBinaryLimit {
		return fmt.Errorf("invalid agent download size")
	}
	if err := verifyRelease(context.Background(), releases, url, version, binary); err != nil {
		return err
	}
	if err := binary.Chmod(0755); err != nil {
		return err
	}
	if err := binary.Close(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := verifyAgentVersion(ctx, binary.Name(), version); err != nil {
		return err
	}
	return os.Rename(binary.Name(), destination)
}

func CheckIfAgentIsRunning() {
	procList, _ := runner.Run("ps", "ax")
	out := strings.Split(procList, "\n")
	counter := 0
	for _, proc := range out {
		if strings.Contains(proc, "./sysward") && !strings.Contains(proc, "cd") && !strings.Contains(proc, "sudo") {
			counter++
		}
	}
	if counter > 1 {
		logging.LogMsg(fmt.Sprintf("Sysward already running, exiting. Running: %d", counter))
		panic("Sysward already running, exiting.")
	} else {
		logging.LogMsg("Sysward is starting.")
	}
}

func runStandardAgent() {
	flag.StringVar(&group, "group", "", "join this group automatically or create it")
	flag.StringVar(&customHostname, "custom-hostname", "", "set the custom hostname for this machine")
	flag.StringVar(&hostname, "hostname", "", "set the hostname for this machine")
	flag.BoolVar(&displayVersion, "version", false, "display current version")
	flag.BoolVar(&unregisterAgent, "unregister", false, "unregister the agent at the dashboard")
	flag.BoolVar(&installingAgent, "install", false, "used when initially installing agent, disables random backoff")

	probe := flag.Bool("probe-hosted", false, "test verified HTTPS to the hosted API without credentials")
	flag.Parse()
	if *probe {
		if !probeStandardHosted() {
			os.Exit(1)
		}
		return
	}
	agent := NewAgent()

	if displayVersion {
		if !acceptUpdateVersion(os.Args[0], "config.json", probeUpdateTransport) {
			fmt.Fprintln(os.Stderr, "Cannot confirm the update connection. Keep the installed agent.")
			os.Exit(1)
		}
		fmt.Printf("SysWard Agent v%d\n", CurrentVersion())
		os.Exit(0)
	}

	// if we're not installing the agent, back off
	if !installingAgent && !unregisterAgent {
		rand.Seed(time.Now().Unix())
		sleepTime := rand.Intn(59) + 1
		logging.LogMsg(fmt.Sprintf("Random backoff time: %d", sleepTime))
		time.Sleep(time.Duration(sleepTime) * time.Second)
	}

	// launchd serializes runs of the macOS service.
	if runtime.GOOS != "darwin" {
		CheckIfAgentIsRunning()
	}
	agent.Startup()

	if unregisterAgent {
		if err := UnregisterAgent(); err != nil {
			logging.LogMsg("Could not unregister SysWard")
			os.Exit(1)
		}
		os.Exit(0)
	}

	if runtime.GOOS != "darwin" {
		agent.InstallCron()
	}

	// set Protocol to https if getting a 301 moved
	client := GetHttpClient()
	apiEndpoint := fmt.Sprintf("%s://%s", config.Config().Protocol, config.Config().Host)
	logging.LogMsg("Protocol: " + config.Config().Protocol)
	resp, err := client.Get(apiEndpoint)
	if err != nil {
		logging.LogMsg("Error connecting to the API")
	}

	if err == nil {
		if resp.TLS != nil {
			logging.LogMsg("API using https, switching config protocol")
			newConfig := config.Config()
			newConfig.Protocol = "https"
			config = SyswardConfig{AgentConfig: newConfig}
			logging.LogMsg("Config protocol: " + config.Config().Protocol)
		}
	}

	agent.Run()
}
