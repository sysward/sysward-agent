package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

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

// rebootNotNeeded is what the agent reports for a restart job that reaches a
// host which does not need a restart.
const rebootNotNeeded = "the host does not need a restart"

// rebootTooLate is what the agent reports for a restart job it was handed too
// late: the restart would happen after the time the server gave for it.
const rebootTooLate = "the maintenance window closes before the restart could happen"

// rebootAfterFailedUpgrade is what the agent reports for a restart job that
// came with an upgrade which then failed.
const rebootAfterFailedUpgrade = "an upgrade in the same run failed"

// The commands of a restart are run as root, so they are taken from the
// system's own directories by their full path and never looked up through
// PATH: a directory earlier in PATH that someone else can write to would
// otherwise decide what runs. Cron starts the agent with a short PATH that
// has no sbin on most systems, which is one more reason not to rely on it.
var systemDirs = []string{"/usr/sbin", "/sbin", "/usr/bin", "/bin"}

// Seams for the tests: nothing here restarts the machine a test runs on.
var (
	rebootGOOS   = runtime.GOOS
	clockNow     = time.Now
	needsRestart = func() bool { return rebootRequired() }
	isExecutable = func(path string) bool {
		info, err := os.Stat(path)
		return err == nil && !info.IsDir() && info.Mode()&0111 != 0
	}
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
	if shutdown, ok := findCommand("shutdown"); ok {
		out, err := runner.Run(shutdown, "-r", fmt.Sprintf("+%d", rebootDelayMinutes), rebootMessage)
		if err != nil {
			return fmt.Errorf("[job] scheduling the restart failed: %v: %s", err, strings.TrimSpace(out))
		}
		return nil
	}
	// No shutdown command (BusyBox systems): wait the same minute, then ask
	// the init system to restart, from a process that outlives this one.
	reboot, ok := findCommand("reboot")
	if !ok {
		return errors.New("[job] scheduling the restart failed: no shutdown or reboot command on this host")
	}
	sh, okSh := findCommand("sh")
	sleep, okSleep := findCommand("sleep")
	if !okSh || !okSleep {
		return errors.New("[job] scheduling the restart failed: no shutdown command, and no sh or sleep to wait with, on this host")
	}
	if err := startDetached(sh, "-c", fmt.Sprintf("%s %d && %s", sleep, rebootDelayMinutes*60, reboot)); err != nil {
		return fmt.Errorf("[job] scheduling the restart failed: %v", err)
	}
	return nil
}

// findCommand is the full path of the command in the first of the system's
// directories that has it.
func findCommand(name string) (string, bool) {
	for _, dir := range systemDirs {
		if path := dir + "/" + name; isExecutable(path) {
			return path, true
		}
	}
	return "", false
}

// runRebootJob handles one restart job and reports it. It returns true when
// the system has been told to restart.
//
// The server decides to send a restart from what the host last reported, and
// the agent asks for jobs before it checks in, so that report can be from
// before the host's latest boot. Only the host knows at this moment: when it
// does not need a restart, none is done and the job is reported as skipped.
//
// received is when this run was given the job. The server says how long the
// agent then has (restartLimit): a job that waited behind slow upgrades, or
// reached the host late, is reported as skipped when the restart would
// happen after that.
func runRebootJob(job Job, received time.Time) bool {
	if rebootSupported(rebootGOOS) && !needsRestart() {
		logging.LogMsg("[job] restart requested by SysWard, and the host does not need one: skipped")
		api.JobSkipped(job, rebootNotNeeded)
		return false
	}
	if limit, ok := restartLimit(job); ok && clockNow().Add(rebootDelayMinutes*time.Minute).After(received.Add(limit)) {
		logging.LogMsg("[job] restart requested by SysWard, and its maintenance window would be over first: skipped")
		api.JobSkipped(job, rebootTooLate)
		return false
	}
	logging.LogMsg(fmt.Sprintf("[job] restart requested by SysWard, in %d minute", rebootDelayMinutes))
	if err := scheduleReboot(); err != nil {
		logging.LogMsg(err.Error())
		api.JobFailure(job, err.Error())
		return false
	}
	logging.LogMsg(fmt.Sprintf("[job] Posting back for job: %d", job.JobId))
	api.JobPostBack(job)
	return true
}

// restartLimit is how long after the job was handed out the restart may
// still happen: the server sends "within=<seconds>" as the job's value, the
// time left in the maintenance window. It is relative to the answer and not a
// time of day, so a host whose clock is wrong keeps to it all the same. A
// server that sends no such value sets no limit.
func restartLimit(job Job) (time.Duration, bool) {
	const prefix = "within="
	if !strings.HasPrefix(job.PackageName, prefix) {
		return 0, false
	}
	seconds, err := strconv.Atoi(strings.TrimPrefix(job.PackageName, prefix))
	if err != nil || seconds < 0 {
		return 0, false
	}
	return time.Duration(seconds) * time.Second, true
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
