package main

import (
	"errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// withRebootSeams points the restart code at fakes for one test and puts the
// real ones back afterwards. present lists the commands "installed" on the
// fake host. It returns the detached commands that were started.
func withRebootSeams(t *testing.T, goos string, present ...string) *[][]string {
	t.Helper()
	oldGOOS, oldLook, oldStart, oldRunner := rebootGOOS, lookPath, startDetached, runner
	t.Cleanup(func() { rebootGOOS, lookPath, startDetached, runner = oldGOOS, oldLook, oldStart, oldRunner })
	rebootGOOS = goos
	lookPath = func(name string) (string, error) {
		for _, p := range present {
			if p == name {
				return "/sbin/" + name, nil
			}
		}
		return "", errors.New("not found")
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
	r.On("Run", "shutdown", []string{"-r", "+1", rebootMessage}).Return("", nil).Once()
	runner = r
	require.NoError(t, scheduleReboot())
	r.AssertExpectations(t)
	require.Empty(t, *started, "shutdown did the scheduling")
}

func TestRestartThatCannotBeScheduledIsAnError(t *testing.T) {
	withRebootSeams(t, "linux", "shutdown")
	r := new(MockRunner)
	r.On("Run", "shutdown", mock.Anything).Return("Failed to connect to bus", errors.New("exit status 1")).Once()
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
	require.Equal(t, [][]string{{"sh", "-c", "sleep 60 && reboot"}}, *started)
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
	withRebootSeams(t, "linux", "shutdown")
	oldPM, oldAPI, oldReader := packageManager, api, fileReader
	t.Cleanup(func() { packageManager, api, fileReader = oldPM, oldAPI, oldReader })

	var order []string
	pm := new(MockPackageManager)
	pm.On("UpdatePackage", "openssl").Run(func(mock.Arguments) { order = append(order, "upgrade") }).Return(nil).Once()
	r := new(MockRunner)
	r.On("Run", "shutdown", []string{"-r", "+1", rebootMessage}).Run(func(mock.Arguments) { order = append(order, "restart") }).Return("", nil).Once()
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
	r.On("Run", "shutdown", mock.Anything).Return("no", errors.New("exit status 1")).Once()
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
