package main

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"syscall"

	"github.com/sysward/sysward-agent/logging"
)

// A restart is a job like any other: SysWard sends it only for a host whose
// group has asked for restarts, and only to an agent that says it can do them
// (the "reboot" capability in the check-in). An older agent never lists the
// capability and is never sent the job.
const (
	rebootJobType    = "reboot"
	rebootCapability = "reboot"
	// The system is told to restart in one minute, not at once, so that this
	// run can report the job as done and finish its check-in first.
	rebootDelayMinutes = 1
	rebootMessage      = "SysWard: restarting to finish installing updates"
)

var errRebootUnsupported = errors.New("[job] restarting is not supported on this operating system")

// Seams for the tests: nothing here restarts the machine a test runs on.
var (
	rebootGOOS    = runtime.GOOS
	lookPath      = exec.LookPath
	startDetached = func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		// Its own session: the restart must not depend on this process, which
		// cron may have started and will reap.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return cmd.Start()
	}
)

func rebootSupported(goos string) bool {
	return goos == "linux"
}

// agentCapabilities are the job types this agent runs beyond the ones every
// agent has always run.
func agentCapabilities() []string {
	if rebootSupported(rebootGOOS) {
		return []string{rebootCapability}
	}
	return nil
}

// scheduleReboot asks the system to restart in a minute and returns at once.
// It returns an error if the restart could not be scheduled, and then nothing
// has been asked of the system.
func scheduleReboot() error {
	if !rebootSupported(rebootGOOS) {
		return errRebootUnsupported
	}
	if _, err := lookPath("shutdown"); err == nil {
		out, err := runner.Run("shutdown", "-r", fmt.Sprintf("+%d", rebootDelayMinutes), rebootMessage)
		if err != nil {
			return fmt.Errorf("[job] scheduling the restart failed: %v: %s", err, strings.TrimSpace(out))
		}
		return nil
	}
	// No shutdown command (BusyBox systems): wait the same minute, then ask
	// the init system to restart, from a process that outlives this one.
	if _, err := lookPath("reboot"); err != nil {
		return errors.New("[job] scheduling the restart failed: no shutdown or reboot command on this host")
	}
	if err := startDetached("sh", "-c", fmt.Sprintf("sleep %d && reboot", rebootDelayMinutes*60)); err != nil {
		return fmt.Errorf("[job] scheduling the restart failed: %v", err)
	}
	return nil
}

func runRebootJob() error {
	logging.LogMsg(fmt.Sprintf("[job] restart requested by SysWard, in %d minute", rebootDelayMinutes))
	return scheduleReboot()
}

// rebootLast puts a restart after every other job of the same batch, keeping
// the order of the rest. Whatever else was queued is done before the machine
// goes down. More than one restart job is still one restart: the first
// schedules it and the others have nothing left to do.
func rebootLast(jobs []Job) []Job {
	ordered := make([]Job, len(jobs))
	copy(ordered, jobs)
	sort.SliceStable(ordered, func(i, j int) bool {
		return ordered[i].JobType != rebootJobType && ordered[j].JobType == rebootJobType
	})
	return ordered
}
