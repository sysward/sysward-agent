package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/ioutil"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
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
	if err := testAgentCycle(t, "", nil, "", nil, httptest.NewServer); err != nil {
		t.Fatal(err)
	}
}

func TestSelfUpdateKeepsCheckIn(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a version probe")
	}
	current := CurrentVersion()
	probe, err := os.ReadFile(buildVersionProbe(t, current+1))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, platform string
		version        int64
		archErr        error
	}{
		{"linux", "linux", current + 1, nil},
		{"freebsd", "freebsd", current + 1, nil},
		{"openbsd", "openbsd", current + 1, nil},
		{"macos", "darwin", current + 1, nil},
		{"wrong-version", "linux", current + 2, nil},
		{"architecture-failure", "linux", current + 1, errors.New("uname failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.platform == "darwin" && runtime.GOOS != "darwin" {
				t.Skip("needs the macOS signature verifier")
			}
			dest := filepath.Join(t.TempDir(), "sysward")
			old := []byte("original")
			if err := os.WriteFile(dest, old, 0700); err != nil {
				t.Fatal(err)
			}
			manifest, binary := "/version", "/sysward_x86_64"
			body := fmt.Sprint(tc.version)
			switch tc.platform {
			case "darwin":
				manifest = "/macos-" + runtime.GOARCH + ".release"
				binary = fmt.Sprintf("/macos-%s/%d/sysward", runtime.GOARCH, tc.version)
				body += fmt.Sprintf(" %x", sha256.Sum256(probe))
			case "freebsd", "openbsd":
				binary = "/sysward_" + tc.platform + "_" + runtime.GOARCH
			}
			var requests int32
			releases := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&requests, 1)
				switch r.URL.Path {
				case manifest:
					io.WriteString(w, body)
				case binary:
					w.Write(probe)
				default:
					t.Errorf("unexpected release path %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer releases.Close()
			if err := testAgentCycle(t, tc.platform, releases, dest, tc.archErr, httptest.NewServer); err != nil {
				t.Fatal(err)
			}
			want, calls := probe, int32(2)
			if tc.version != current+1 || tc.archErr != nil {
				want = old
			}
			if tc.archErr != nil {
				calls = 1
			}
			if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("unexpected installed file after update: %v", err)
			}
			if atomic.LoadInt32(&requests) != calls || CurrentVersion() != current {
				t.Fatal("unexpected update retry or running version change")
			}
		})
	}
}

func testAgentCycle(t *testing.T, platform string, releases *httptest.Server, dest string, archErr error,
	startAPI func(http.Handler) *httptest.Server) error {
	t.Helper()
	previousConfig, previousRunner, previousReader, previousPM, previousLinux := config, runner, fileReader, packageManager, agent.linux
	defer func() {
		config, runner, fileReader, packageManager, agent.linux = previousConfig, previousRunner, previousReader, previousPM, previousLinux
	}()
	t.Setenv("SKIP_UPDATES", fmt.Sprint(releases == nil))
	// Run() pings the API; point it at a local server so the test neither
	// depends on config set by an earlier test nor dials config.json's host.
	t.Setenv("HTTPS_PROXY", "")
	checkedIn := make(chan string, 2)
	var pings, jobs, reports int32
	server := startAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/ping":
			atomic.AddInt32(&pings, 1)
			if r.PostFormValue("version") != Version {
				t.Error("ping reported the wrong running version")
			}
		case "/api/v1/jobs":
			atomic.AddInt32(&jobs, 1)
			io.WriteString(w, "[]")
		case "/api/v1/agent":
			atomic.AddInt32(&reports, 1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			select {
			case checkedIn <- string(body):
			default:
				t.Error("extra check-in")
			}
		}
	}))
	defer server.Close()
	settings := ConfigSettings{Host: server.Listener.Addr().String(), Protocol: "http", ApiKey: "test", VerifyTLS: server.TLS != nil}
	if releases != nil {
		settings.ReleaseURL = releases.URL
	}
	config = SyswardConfig{AgentConfig: settings}
	// rebootRequired() reads /var/run/reboot-required only on debian.
	agent.linux = "debian"
	r := new(MockRunner)
	r.On("Run", "uname", []string{"-m"}).Return("x86_64", archErr).Maybe()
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

	if settings.VerifyTLS {
		agentData.Crypto.CertStatus = "trusted"
		agentData.Crypto.AgentTLS = verifiedUpdateGroup
	}
	want, err := agentData.ToJson()
	if err != nil {
		t.Fatal(err)
	}
	oldAPI := api
	defer func() { api = oldAPI }()

	var reportErr error
	Convey("Agent run should checkin, and gather system information", t, func() {
		agent := Agent{queryCrypto: func(name string, args ...string) string {
			if name == "ssh" {
				return "mlkem768x25519-sha256"
			}
			return ""
		}}
		agent.applyConfig(settings)
		if releases == nil {
			reportErr = agent.Run()
		} else {
			reportErr = agent.run(platform, releases.Client(), dest)
		}
		So(atomic.LoadInt32(&pings), ShouldEqual, 2)
		So(atomic.LoadInt32(&jobs), ShouldEqual, 1)
		So(atomic.LoadInt32(&reports), ShouldEqual, 1)
		select {
		case got := <-checkedIn:
			So(got, ShouldEqual, want)
		default:
			t.Fatal("no check-in")
		}
	})
	return reportErr
}
