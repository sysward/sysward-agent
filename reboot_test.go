package main

import (
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// withRebootSeams points the restart code at fakes for one test and puts the
// real ones back afterwards. present lists the commands "installed" on the
// fake host. It returns the detached commands that were started.
func withRebootSeams(t *testing.T, goos string, present ...string) *[][]string {
	t.Helper()
	oldGOOS, oldClock, oldStart, oldRunner := rebootGOOS, clockNow, startDetached, runner
	oldNeeds, oldExec := needsRestart, isExecutable
	t.Cleanup(func() {
		rebootGOOS, clockNow, startDetached, runner = oldGOOS, oldClock, oldStart, oldRunner
		needsRestart, isExecutable = oldNeeds, oldExec
	})
	rebootGOOS = goos
	// The fake host needs a restart. Its sh and sleep are in /bin, and the
	// commands a test names are in /usr/sbin.
	needsRestart = func() bool { return true }
	isExecutable = func(path string) bool {
		if path == "/bin/sh" || path == "/bin/sleep" {
			return true
		}
		for _, p := range present {
			if path == "/usr/sbin/"+p {
				return true
			}
		}
		return false
	}
	started := &[][]string{}
	startDetached = func(name string, args ...string) error {
		*started = append(*started, append([]string{name}, args...))
		return nil
	}
	return started
}

func TestOnlyLinuxSaysItCanRestart(t *testing.T) {
	for goos, want := range map[string][]string{
		"linux":   {"reboot"},
		"darwin":  nil,
		"freebsd": nil,
		"openbsd": nil,
	} {
		withRebootSeams(t, goos)
		require.Equal(t, want, agentCapabilities(), goos)
	}
}

func TestCheckInCarriesCapabilitiesOnlyWhenThereAreSome(t *testing.T) {
	with, err := AgentData{Capabilities: []string{"reboot"}}.ToJson()
	require.NoError(t, err)
	require.Contains(t, with, `"capabilities":["reboot"]`)
	without, err := AgentData{}.ToJson()
	require.NoError(t, err)
	require.NotContains(t, without, "capabilities", "an agent with none sends what it always sent")
}

func TestRestartIsScheduledAMinuteAhead(t *testing.T) {
	started := withRebootSeams(t, "linux", "shutdown", "reboot")
	r := new(MockRunner)
	r.On("Run", "/usr/sbin/shutdown", []string{"-r", "+1", rebootMessage}).Return("", nil).Once()
	runner = r
	require.NoError(t, scheduleReboot())
	r.AssertExpectations(t)
	require.Empty(t, *started, "shutdown did the scheduling")
}

func TestRestartThatCannotBeScheduledIsAnError(t *testing.T) {
	withRebootSeams(t, "linux", "shutdown")
	r := new(MockRunner)
	r.On("Run", "/usr/sbin/shutdown", mock.Anything).Return("Failed to connect to bus", errors.New("exit status 1")).Once()
	runner = r
	err := scheduleReboot()
	require.Error(t, err)
	require.Contains(t, err.Error(), "Failed to connect to bus")
}

func TestRestartWithoutAShutdownCommandWaitsThenReboots(t *testing.T) {
	started := withRebootSeams(t, "linux", "reboot")
	r := new(MockRunner)
	runner = r
	require.NoError(t, scheduleReboot())
	require.Equal(t, [][]string{{"/bin/sh", "-c", "/bin/sleep 60 && /usr/sbin/reboot"}}, *started)
	r.AssertNotCalled(t, "Run", mock.Anything, mock.Anything)
}

func TestRestartWithNoCommandAtAllIsAnError(t *testing.T) {
	started := withRebootSeams(t, "linux")
	require.Error(t, scheduleReboot())
	require.Empty(t, *started)
}

func TestRestartIsRefusedOffLinux(t *testing.T) {
	for _, goos := range []string{"darwin", "freebsd", "openbsd"} {
		started := withRebootSeams(t, goos, "shutdown", "reboot")
		r := new(MockRunner)
		runner = r
		require.ErrorIs(t, scheduleReboot(), errRebootUnsupported, goos)
		require.Empty(t, *started, goos)
		r.AssertNotCalled(t, "Run", mock.Anything, mock.Anything)
	}
}

func TestRestartGoesAfterEverythingElse(t *testing.T) {
	jobs := []Job{
		{JobId: 1, JobType: "reboot"},
		{JobId: 2, JobType: "upgrade-package", PackageName: "a"},
		{JobId: 3, JobType: "hold-package", PackageName: "b"},
		{JobId: 4, JobType: "reboot"},
		{JobId: 5, JobType: "upgrade-package", PackageName: "c"},
	}
	var ids []int
	for _, j := range rebootLast(jobs) {
		ids = append(ids, j.JobId)
	}
	require.Equal(t, []int{2, 3, 5, 1, 4}, ids)
	require.Equal(t, 1, jobs[0].JobId, "the caller's slice is left as it was")
}

// A batch with upgrades and two restart jobs: the upgrades run first, the
// system is asked to restart once, and every job is reported.
func TestABatchRestartsOnceAfterItsUpgrades(t *testing.T) {
	localJobPing(t)
	withRebootSeams(t, "linux", "shutdown")
	oldPM, oldAPI, oldReader := packageManager, api, fileReader
	t.Cleanup(func() { packageManager, api, fileReader = oldPM, oldAPI, oldReader })

	var order []string
	pm := new(MockPackageManager)
	pm.On("UpdatePackage", "openssl").Run(func(mock.Arguments) { order = append(order, "upgrade") }).Return(nil).Once()
	r := new(MockRunner)
	r.On("Run", "/usr/sbin/shutdown", []string{"-r", "+1", rebootMessage}).Run(func(mock.Arguments) { order = append(order, "restart") }).Return("", nil).Once()
	a := new(MockSyswardApi)
	first := Job{JobId: 7, JobType: "reboot"}
	upgrade := Job{JobId: 8, JobType: "upgrade-package", PackageName: "openssl"}
	second := Job{JobId: 9, JobType: "reboot"}
	for _, j := range []Job{first, upgrade, second} {
		a.On("JobPostBack", j).Return().Once()
	}
	f := new(MockReader)
	f.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("uid123"), nil)
	f.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	packageManager, api, fileReader, runner = pm, a, f, r

	runAllJobs([]Job{first, upgrade, second})

	require.True(t, reflect.DeepEqual([]string{"upgrade", "restart"}, order), "%v", order)
	pm.AssertExpectations(t)
	r.AssertExpectations(t)
	a.AssertExpectations(t)
}

// A restart that could not be scheduled is reported as a failed job, with the
// reason, and nothing is started behind the server's back.
func TestAFailedRestartIsReportedAsFailed(t *testing.T) {
	started := withRebootSeams(t, "linux", "shutdown")
	oldAPI := api
	t.Cleanup(func() { api = oldAPI })
	r := new(MockRunner)
	r.On("Run", "/usr/sbin/shutdown", mock.Anything).Return("no", errors.New("exit status 1")).Once()
	runner = r
	a := new(MockSyswardApi)
	job := Job{JobId: 3, JobType: "reboot"}
	a.On("JobFailure", job, "[job] scheduling the restart failed: exit status 1: no").Return().Once()
	api = a
	job.run()
	a.AssertExpectations(t)
	a.AssertNotCalled(t, "JobPostBack", mock.Anything)
	require.Empty(t, *started)
}

// The server decides from the host's last report, which can be older than the
// host's latest boot. A host that does not need a restart does none, and says so.
func TestARestartTheHostDoesNotNeedIsSkipped(t *testing.T) {
	started := withRebootSeams(t, "linux", "shutdown", "reboot")
	oldAPI := api
	t.Cleanup(func() { api = oldAPI })
	needsRestart = func() bool { return false }
	r := new(MockRunner)
	runner = r
	a := new(MockSyswardApi)
	job := Job{JobId: 11, JobType: "reboot"}
	a.On("JobSkipped", job, rebootNotNeeded).Return().Once()
	api = a

	job.run()

	a.AssertExpectations(t)
	a.AssertNotCalled(t, "JobPostBack", mock.Anything)
	a.AssertNotCalled(t, "JobFailure", mock.Anything, mock.Anything)
	r.AssertNotCalled(t, "Run", mock.Anything, mock.Anything)
	require.Empty(t, *started)
}

// Two restart jobs in a batch, and the first cannot be scheduled: the second
// is tried too and is not reported as done on the strength of the first.
func TestAFailedRestartDoesNotCoverTheNextOne(t *testing.T) {
	localJobPing(t)
	withRebootSeams(t, "linux", "shutdown")
	oldAPI, oldReader := api, fileReader
	t.Cleanup(func() { api, fileReader = oldAPI, oldReader })
	r := new(MockRunner)
	r.On("Run", "/usr/sbin/shutdown", mock.Anything).Return("no", errors.New("exit status 1")).Once()
	r.On("Run", "/usr/sbin/shutdown", mock.Anything).Return("", nil).Once()
	runner = r
	a := new(MockSyswardApi)
	first, second, third := Job{JobId: 1, JobType: "reboot"}, Job{JobId: 2, JobType: "reboot"}, Job{JobId: 3, JobType: "reboot"}
	a.On("JobFailure", first, "[job] scheduling the restart failed: exit status 1: no").Return().Once()
	a.On("JobPostBack", second).Return().Once()
	a.On("JobPostBack", third).Return().Once()
	f := new(MockReader)
	f.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("uid123"), nil)
	f.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	api, fileReader = a, f

	runAllJobs([]Job{first, second, third})

	a.AssertExpectations(t)
	r.AssertExpectations(t)
}

// Cron runs the agent with a PATH that has no sbin on most systems.
func TestRestartCommandsAreFoundInSbinWithoutPath(t *testing.T) {
	started := withRebootSeams(t, "linux")
	isExecutable = func(path string) bool { return path == "/usr/sbin/shutdown" }
	r := new(MockRunner)
	r.On("Run", "/usr/sbin/shutdown", []string{"-r", "+1", rebootMessage}).Return("", nil).Once()
	runner = r
	require.NoError(t, scheduleReboot())
	r.AssertExpectations(t)
	require.Empty(t, *started)

	started = withRebootSeams(t, "linux")
	isExecutable = func(path string) bool { return path == "/sbin/reboot" || path == "/bin/sh" || path == "/usr/bin/sleep" }
	require.NoError(t, scheduleReboot())
	require.Equal(t, [][]string{{"/bin/sh", "-c", "/usr/bin/sleep 60 && /sbin/reboot"}}, *started)
}

// The commands of a restart run as root and are never looked up through PATH:
// a program of the same name in a directory earlier in PATH is not run.
func TestRestartCommandsAreNeverTakenFromPath(t *testing.T) {
	dir := t.TempDir()
	planted := dir + "/shutdown"
	require.NoError(t, os.WriteFile(planted, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))

	started := withRebootSeams(t, "linux")
	seen := []string{}
	isExecutable = func(path string) bool {
		seen = append(seen, path)
		return path == "/sbin/shutdown"
	}
	r := new(MockRunner)
	r.On("Run", "/sbin/shutdown", []string{"-r", "+1", rebootMessage}).Return("", nil).Once()
	runner = r
	require.NoError(t, scheduleReboot())
	r.AssertExpectations(t)
	require.Empty(t, *started)
	require.NotContains(t, seen, planted)
	for _, path := range seen {
		require.True(t, strings.HasPrefix(path, "/usr/sbin/") || strings.HasPrefix(path, "/sbin/") ||
			strings.HasPrefix(path, "/usr/bin/") || strings.HasPrefix(path, "/bin/"), path)
	}
}

// The server says how long the agent has, counted from when it was handed the
// job. A restart that would happen after that is skipped and reported.
func TestARestartThatWouldFallAfterItsWindowIsSkipped(t *testing.T) {
	withRebootSeams(t, "linux", "shutdown")
	oldAPI := api
	t.Cleanup(func() { api = oldAPI })
	received := time.Date(2026, 12, 9, 2, 50, 0, 0, time.UTC)

	for name, c := range map[string]struct {
		value   string
		elapsed time.Duration
		restart bool
	}{
		"plenty of time":                   {"within=600", 10 * time.Second, true},
		"the restart lands just inside":    {"within=600", 9 * time.Minute, true},
		"the upgrades before it took long": {"within=600", 9*time.Minute + time.Second, false},
		"handed out with no time left":     {"within=30", 0, false},
		"no limit from an older server":    {"restart", 3 * time.Hour, true},
		"a value that is not a number":     {"within=soon", 3 * time.Hour, true},
		"a negative value sets no limit":   {"within=-5", 3 * time.Hour, true},
	} {
		t.Run(name, func(t *testing.T) {
			clockNow = func() time.Time { return received.Add(c.elapsed) }
			job := Job{JobId: 7, JobType: "reboot", PackageName: c.value}
			a := new(MockSyswardApi)
			r := new(MockRunner)
			if c.restart {
				r.On("Run", "/usr/sbin/shutdown", []string{"-r", "+1", rebootMessage}).Return("", nil).Once()
				a.On("JobPostBack", job).Return().Once()
			} else {
				a.On("JobSkipped", job, rebootTooLate).Return().Once()
			}
			api, runner = a, r
			require.Equal(t, c.restart, runRebootJob(job, received))
			a.AssertExpectations(t)
			r.AssertExpectations(t)
		})
	}
}

// A host is not restarted after an upgrade of the same run failed.
func TestNoRestartAfterAnUpgradeOfTheSameRunFailed(t *testing.T) {
	localJobPing(t)
	withRebootSeams(t, "linux", "shutdown")
	oldPM, oldAPI, oldReader := packageManager, api, fileReader
	t.Cleanup(func() { packageManager, api, fileReader = oldPM, oldAPI, oldReader })

	pm := new(MockPackageManager)
	pm.On("UpdatePackage", "linux-image-generic").Return(errors.New("dpkg was interrupted")).Once()
	r := new(MockRunner)
	a := new(MockSyswardApi)
	upgrade := Job{JobId: 8, JobType: "upgrade-package", PackageName: "linux-image-generic"}
	restart := Job{JobId: 9, JobType: "reboot", PackageName: "within=3600"}
	a.On("JobFailure", upgrade, "dpkg was interrupted").Return().Once()
	a.On("JobSkipped", restart, rebootAfterFailedUpgrade).Return().Once()
	f := new(MockReader)
	f.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("uid123"), nil)
	f.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	packageManager, api, fileReader, runner = pm, a, f, r

	runAllJobs([]Job{restart, upgrade})

	pm.AssertExpectations(t)
	a.AssertExpectations(t)
	r.AssertNotCalled(t, "Run", "/usr/sbin/shutdown", mock.Anything)
}

// The request for jobs says what this binary can do, so that a restart is
// handed only to a binary that knows it.
func TestTheRequestForJobsSaysWhatTheAgentCanDo(t *testing.T) {
	withRebootSeams(t, "linux")
	oldConfig := config
	t.Cleanup(func() { config = oldConfig })
	config = SyswardConfig{AgentConfig: ConfigSettings{Host: "sysward.example", Protocol: "https", ApiKey: "k"}}
	require.Equal(t, "https://sysward.example/api/v1/jobs?uid=abc&api_key=k&capabilities=reboot", config.fetchJobUrl("abc"))

	rebootGOOS = "darwin"
	require.Equal(t, "https://sysward.example/api/v1/jobs?uid=abc&api_key=k", config.fetchJobUrl("abc"), "an agent with none asks as it always did")
}
