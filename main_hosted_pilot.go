//go:build hostedpilot && linux && go1.26

// The module targets Go 1.17. Enable the hybrid default only for this binary.
//go:debug tlsmlkem=1

package main

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
)

const hostedPilot = true
const hostedAPI = "sysward.com"

// All pilot API paths use this client, including the one constructed before
// startup reads config.json. No request follows a redirect or retries insecurely.
func GetHttpClient() http.Client {
	client := newHTTPClient(&tls.Config{MinVersion: tls.VersionTLS12})
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return client
}

func main() {
	if err := runPilot(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runPilot(args []string) error {
	if len(args) == 1 && args[0] == "-probe" {
		return probeHostedAPI()
	}
	if len(args) != 2 || args[0] != "-run-on" || args[1] == "" {
		return errors.New("use -probe or -run-on <approved Linux hostname>")
	}
	name, err := os.Hostname()
	if err != nil || name != args[1] {
		return errors.New("pilot hostname does not match this machine")
	}
	if err := os.Chdir("/opt/sysward/bin"); err != nil {
		return err
	}
	uid, err := os.ReadFile("uid")
	if err != nil || strings.TrimSpace(string(uid)) == "" {
		return errors.New("the pilot needs an existing agent identity")
	}

	raw, err := os.ReadFile("config.json")
	var settings ConfigSettings
	if err != nil || json.Unmarshal(raw, &settings) != nil {
		return errors.New("cannot read the agent configuration")
	}
	if err := validatePilot(settings); err != nil {
		return err
	}
	a := NewAgent()
	CheckIfAgentIsRunning()
	a.preparePlatform("linux")
	// Use the existing enrollment for one run. Never install cron or allow
	// the regular update channel to replace the installed binary.
	settings.SkipSelfUpdate = true
	config = SyswardConfig{AgentConfig: settings}
	if err := a.Run(); err != nil {
		return err
	}
	if a.observation.transport != "hybrid" && a.observation.transport != "classical" {
		return errors.New("check-in succeeded without a verified job response")
	}
	fmt.Println("Verified job connection:", a.observation.transport)
	return nil
}

func validatePilot(s ConfigSettings) error {
	if s.Host != hostedAPI || s.Protocol != "https" || strings.TrimSpace(s.ApiKey) == "" {
		return errors.New("the pilot requires an existing https://sysward.com enrollment")
	}
	return nil
}

// The probe needs neither a local enrollment nor credentials. The API can
// reject HEAD. The TLS result is independent of endpoint authorization.
func probeHostedAPI() error {
	client := GetHttpClient()
	resp, err := client.Head("https://" + hostedAPI + "/api/v1/agent")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return errors.New("the hosted API returned a redirect")
	}
	state := resp.TLS
	if state == nil || len(state.VerifiedChains) == 0 {
		return errors.New("no verified TLS connection")
	}
	fmt.Printf("Verified %s %s, HTTP %d\n", tls.VersionName(state.Version), state.CurveID, resp.StatusCode)
	return nil
}
