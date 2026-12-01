package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sysward/sysward-agent/logging"
)

const updateResponsePath = "/opt/sysward/bin/macos-update-response.json"

type macOSUpdateRequest struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Version string `json:"version"`
}

type macOSUpdateResponse struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func (*MacOSPackageManager) updateMode() string {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/profiles", "status", "-type", "enrollment")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return "unknown"
	}
	for _, line := range strings.Split(string(out), "\n") {
		value := strings.TrimSpace(line)
		if value == "MDM enrollment: No" {
			return "local"
		}
		if value == "MDM enrollment: Yes" || strings.HasPrefix(value, "MDM enrollment: Yes (") {
			return "enrolled"
		}
	}
	return "unknown"
}

func (pm *MacOSPackageManager) checkUpdateRequest() {
	if err := pm.handleUpdateRequest(); err != nil {
		logging.LogMsg(fmt.Sprintf("macOS update request: %v", err))
	}
}

func (pm *MacOSPackageManager) handleUpdateRequest() error {
	client := GetHttpClient()
	settings := config.Config()
	endpoint := url.URL{
		Scheme: settings.Protocol, Host: settings.Host, Path: "/api/v1/macos-update",
		RawQuery: url.Values{"api_key": {settings.ApiKey}}.Encode(),
	}
	call := func(method string, body io.Reader) (*http.Response, error) {
		req, err := http.NewRequest(method, endpoint.String(), body)
		if err != nil {
			return nil, errors.New("invalid SysWard update request URL")
		}
		req.Header.Set("X-Sysward-Uid", getSystemUID())
		req.Header.Set("Content-Type", "application/json")
		response, err := client.Do(req)
		if err != nil {
			return nil, errors.New("could not reach the SysWard update endpoint")
		}
		return response, nil
	}
	response, err := call(http.MethodGet, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	// 404 also covers servers that predate the update endpoint.
	if response.StatusCode == http.StatusNoContent || response.StatusCode == http.StatusNotFound {
		return nil
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("checking for an update request returned %s", response.Status)
	}
	var request macOSUpdateRequest
	if err := json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&request); err != nil {
		return errors.New("invalid SysWard update request")
	}
	var reported macOSUpdateResponse
	if saved, err := os.ReadFile(updateResponsePath); err == nil {
		_ = json.Unmarshal(saved, &reported)
	}
	if reported.ID != request.ID || reported.Status == "" {
		offered := false
		for _, update := range pm.updates {
			if update.Section == "macOS" && update.Name == request.Label && update.Candidate_version == request.Version {
				offered = true
				break
			}
		}
		if !offered || request.ID == "" {
			return nil
		}
		status, err := requestMacOSApproval(request.Version)
		if err != nil {
			return err
		}
		if status == "" {
			return nil
		}
		reported = macOSUpdateResponse{ID: request.ID, Status: status}
		data, _ := json.Marshal(reported)
		if err := os.WriteFile(updateResponsePath+".next", data, 0600); err != nil {
			return err
		}
		if err := os.Rename(updateResponsePath+".next", updateResponsePath); err != nil {
			return err
		}
	}
	data, _ := json.Marshal(reported)
	posted, err := call(http.MethodPost, bytes.NewReader(data))
	if err != nil {
		return err
	}
	defer posted.Body.Close()
	if posted.StatusCode != http.StatusNoContent {
		return fmt.Errorf("reporting update request progress returned %s", posted.Status)
	}
	return nil
}

var macOSReleaseVersion = regexp.MustCompile(`^\d{1,3}(\.\d{1,3}){1,2}$`)

const macOSApprovalDialog = `on run argv
set requestedVersion to item 1 of argv
set answer to display dialog ("Your SysWard administrator requested macOS " & requestedVersion & ". Select that version in Software Update. If a newer major version is shown, look under Other Updates.") with title "SysWard Software Update" buttons {"Decline", "Open Software Update"} default button "Open Software Update" giving up after 60
if gave up of answer then return "timed_out"
if button returned of answer is "Decline" then return "declined"
return "open"
end run`

func requestMacOSApproval(version string) (string, error) {
	if !macOSReleaseVersion.MatchString(version) {
		return "", errors.New("invalid requested macOS version")
	}
	consoleUID, err := runner.Run("/usr/bin/stat", "-f", "%u", "/dev/console")
	uid := strings.TrimSpace(consoleUID)
	number, parseErr := strconv.Atoi(uid)
	if err != nil || parseErr != nil || number < 500 {
		return "", nil // Wait for a logged-in console user.
	}
	if _, err := runner.Run("/bin/launchctl", "print", "gui/"+uid); err != nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 70*time.Second)
	defer cancel()
	args := []string{"asuser", uid, "/usr/bin/sudo", "-n", "-H", "-u", "#" + uid, "--"}
	result, err := exec.CommandContext(ctx, "/bin/launchctl", append(args, "/usr/bin/osascript", "-e", macOSApprovalDialog, version)...).Output()
	if err != nil {
		return "", errors.New("could not display the macOS update prompt")
	}
	switch response := strings.TrimSpace(string(result)); response {
	case "declined", "timed_out":
		return response, nil
	case "open":
		const settingsURL = "x-apple.systempreferences:com.apple.Software-Update-Settings.extension"
		if err := exec.CommandContext(ctx, "/bin/launchctl", append(args, "/usr/bin/open", settingsURL)...).Run(); err != nil {
			return "", errors.New("could not open macOS Software Update")
		}
		return "awaiting_approval", nil
	default:
		return "", errors.New("unrecognized response to the macOS update prompt")
	}
}
