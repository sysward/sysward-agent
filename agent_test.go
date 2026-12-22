package main

import (
	"io"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

func TestNewAgent(t *testing.T) {
	Convey("Setting up a new agent on Ubuntu", t, func() {
		f := new(MockReader)
		f.On("FileExists", "/etc/apt").Return(true)
		r := new(MockRunner)
		r.On("Run", "whoami", []string{}).Return("root", nil)
		agent := NewAgent()
		So(agent.api.(SyswardApi).observation, ShouldEqual, &agent.observation)
		So(agent.queryCrypto, ShouldNotBeNil)
		runner = r
		config_json, _ := ioutil.ReadFile("config.json")
		f.On("ReadFile", "config.json").Return(config_json, nil)
		f.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("uid123"), nil)
		f.On("FileExists", "/usr/lib/update-notifier/apt-check").Return(true)
		f.On("FileExists", "/etc/apt").Return(true)
		f.On("FileExists", "/usr/bin/python").Return(true)
		f.On("FileExists", "/usr/lib/python2.7/dist-packages/apt/__init__.py").Return(true).Maybe()
		f.On("FileExists", "/usr/lib/python3/dist-packages/apt/__init__.py").Return(true).Maybe()
		f.On("ReadFile", "config.json").Return(config_json, nil)
		r.On("Run", "python", []string{"trex.py"}).Return("", nil)
		fileReader = f
		agent.startup("linux")
		So(agent.runner, ShouldHaveSameTypeAs, SyswardRunner{})
		So(agent.fileReader, ShouldHaveSameTypeAs, SyswardFileReader{})
		So(agent.packageManager, ShouldHaveSameTypeAs, DebianPackageManager{})
	})
}

func TestAgentCronInstall(t *testing.T) {
	Convey("Cron job must be installed", t, func() {
		agent := NewAgent()
		f := new(MockReader)
		Convey("Cron is already installed, upstart config doesnt exist", func() {
			f.On("FileExists", "/etc/crontab").Return(true)
			f.On("ReadFile", "/etc/crontab").Return([]byte("bin && ./sysward"), nil)
			f.On("FileExists", "/etc/init/sysward-agent.conf").Return(false)
			fileReader = f
			agent.InstallCron()
			f.Mock.AssertExpectations(t)
		})

		// TODO: Interface out the cron installation
		Convey("Cron is not installed, upstart config exists", func() {
			r := new(MockRunner)
			w := new(MockWriter)
			f.On("FileExists", "/etc/crontab").Return(true)
			w.On("AppendToFile", "/etc/crontab", "*/5 * * * * root cd /opt/sysward/bin && ./sysward >> /dev/null\n").Return()
			r.On("Run", "/sbin/stop", []string{"sysward-agent"}).Return("", nil)
			r.On("Run", "rm", []string{"-rf", "/etc/init/sysward-agent.conf"}).Return("", nil)
			f.On("ReadFile", "/etc/crontab").Return([]byte(""), nil)
			f.On("FileExists", "/etc/init/sysward-agent.conf").Return(true)
			fileReader = f
			fileWriter = w
			runner = r
			agent.InstallCron()
			f.Mock.AssertExpectations(t)
			r.Mock.AssertExpectations(t)
			w.Mock.AssertExpectations(t)
		})
	})
}

func TestAgentStartup(t *testing.T) {
	Convey("Agent startup should verify root and check pre-req packages", t, func() {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(200)
		}
		server := httptest.NewServer(http.HandlerFunc(handler))
		defer server.Close()
		r := new(MockRunner)
		f := new(MockReader)
		r.On("Run", "whoami", []string{}).Return("root", nil)
		config_json, _ := ioutil.ReadFile("config.json")
		f.On("FileExists", "/etc/apt").Return(true)
		f.On("ReadFile", "config.json").Return(config_json, nil)
		agent := NewAgent()
		runner = r
		fileReader = f
		agent.startup("linux")
		api = SyswardApi{httpClient: http.Client{}}
		f.Mock.AssertExpectations(t)
		r.Mock.AssertExpectations(t)
	})
}

func TestIfAgentIsRunning(t *testing.T) {
	packageManager = DebianPackageManager{}
	Convey("Checking if the agent is running", t, func() {

		Convey("Agent is running", func() {
			r := new(MockRunner)
			r.On("Run", "ps", []string{"ax"}).Return("./sysward\n./sysward", nil)
			runner = r
			So(CheckIfAgentIsRunning, ShouldPanic)
			r.Mock.AssertExpectations(t)
		})

		Convey("Agent isn't running", func() {
			r := new(MockRunner)
			// We're testing the case where its the only process running
			r.On("Run", "ps", []string{"ax"}).Return("./sysward\n", nil)
			runner = r
			So(CheckIfAgentIsRunning, ShouldNotPanic)
			r.Mock.AssertExpectations(t)
		})

	})

	runner = SyswardRunner{}
}

func TestAgentRun(t *testing.T) {
	// Run() calls CheckForUpdate, which fetches updates.sysward.com and then
	// shells out to uname via the mock runner; skip it so the test is hermetic.
	t.Setenv("SKIP_UPDATES", "true")
	// Run() pings the API; point it at a local server so the test neither
	// depends on config set by an earlier test nor dials config.json's host.
	t.Setenv("HTTPS_PROXY", "")
	checkedIn := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/jobs":
			io.WriteString(w, "[]")
		case "/api/v1/agent":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			checkedIn <- string(body)
		}
	}))
	defer server.Close()
	config = SyswardConfig{AgentConfig: ConfigSettings{Host: server.Listener.Addr().String(), Protocol: "http", ApiKey: "test"}}
	// rebootRequired() reads /var/run/reboot-required only on debian.
	agent.linux = "debian"
	r := new(MockRunner)
	r.On("Run", "whoami", []string{}).Return("root", nil)
	r.On("Run", "lsb_release", []string{"-d"}).Return("Description:    Ubuntu 14.04 LTS", nil)
	r.On("Run", "grep", []string{"MemTotal", "/proc/meminfo"}).Return("MemTotal:        1017764 kB", nil)
	r.On("Run", "grep", []string{"name", "/proc/cpuinfo"}).Return("model name      : Intel(R) Core(TM) i7-4850HQ CPU @ 2.30GHz", nil)
	runner = r

	f := new(MockReader)
	f.On("ReadFile", "/sys/class/dmi/id/product_uuid").Return([]byte("UUID"), nil)

	pm := new(MockPackageManager)
	pm.On("UpdatePackageLists").Return(nil)
	pm.On("UpdateCounts").Return(Updates{Regular: 0, Security: 0})
	pm.On("BuildPackageList").Return([]OsPackage{})
	pm.On("GetSourcesList").Return([]Source{})
	pm.On("BuildInstalledPackageList").Return([]string{})
	// A first run (no inventory state yet) sends the whole inventory.
	useTempInventoryState(t)
	pm.On("BuildInstalledInventory").Return([]InstalledPackage{{Name: "bash", Version: "5.1-6ubuntu1.1", Source: "bash", Arch: "amd64"}})

	packageManager = pm

	config_json, _ := ioutil.ReadFile("config.json")
	f.On("FileExists", "/usr/lib/update-notifier/apt-check").Return(true)
	f.On("FileExists", "/var/run/reboot-required").Return(true)
	f.On("ReadFile", "config.json").Return(config_json, nil)
	f.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("uid123"), nil)
	f.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	f.On("FileExists", "/usr/bin/python").Return(true)
	f.On("FileExists", "/usr/lib/python2.7/dist-packages/apt/__init__.py").Return(true).Maybe()
	f.On("FileExists", "/usr/lib/python3/dist-packages/apt/__init__.py").Return(true).Maybe()
	f.On("ReadFile", "/etc/os-release").Return([]byte(`
NAME="Ubuntu"
VERSION="20.04.6 LTS (Focal Fossa)"
ID=ubuntu
ID_LIKE=debian
PRETTY_NAME="Ubuntu 20.04.6 LTS"
VERSION_ID="20.04"
HOME_URL="https://www.ubuntu.com/"
SUPPORT_URL="https://help.ubuntu.com/"
BUG_REPORT_URL="https://bugs.launchpad.net/ubuntu/"
PRIVACY_POLICY_URL="https://www.ubuntu.com/legal/terms-and-policies/privacy-policy"
VERSION_CODENAME=focal
UBUNTU_CODENAME=focal
`), nil)
	fileReader = f

	// The check-in of a Linux agent, whatever system the tests run on: it
	// lists the restart capability.
	wasGOOS := rebootGOOS
	rebootGOOS = "linux"
	defer func() { rebootGOOS = wasGOOS }()

	agentData := AgentData{
		Crypto:             &CryptoInventory{CertStatus: "http", AgentTLS: "http", SSHKEX: "supported", SSHKey: "absent"},
		Packages:           packageManager.BuildPackageList(),
		SystemUpdates:      packageManager.UpdateCounts(),
		OperatingSystem:    getOsInformation(),
		Sources:            packageManager.GetSourcesList(),
		InstalledPackages:  packageManager.BuildInstalledPackageList(),
		InstalledInventory: packageManager.BuildInstalledInventory(),
		RebootRequired:     true,
		Capabilities:       []string{rebootCapability},
	}

	want, err := agentData.ToJson()
	if err != nil {
		t.Fatal(err)
	}
	oldAPI := api
	defer func() { api = oldAPI }()

	Convey("Agent run should checkin, and gather system information", t, func() {
		agent := Agent{queryCrypto: func(name string, args ...string) string {
			if name == "ssh" {
				return "mlkem768x25519-sha256"
			}
			return ""
		}}
		api = SyswardApi{httpClient: *server.Client(), observation: &agent.observation}
		agent.Run()
		select {
		case got := <-checkedIn:
			So(got, ShouldEqual, want)
		default:
			t.Fatal("no check-in")
		}
	})
}
