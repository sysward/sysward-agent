package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Only compatibility builds pin a second build of their exact release.
// The modern binary has no pin, so it cannot replace itself repeatedly.
var hostedBuildSHA256 string

func hostedBuildSupported(platform, release string) bool {
	parts := strings.SplitN(strings.TrimSpace(release), ".", 3)
	if len(parts) < 2 {
		return false
	}
	major, err := strconv.ParseUint(parts[0], 10, 16)
	minor, err2 := strconv.ParseUint(strings.SplitN(parts[1], "-", 2)[0], 10, 16)
	if err != nil || err2 != nil {
		return false
	}
	switch platform {
	case "linux":
		return major > 3 || major == 3 && minor >= 2
	case "darwin":
		return major >= 21 // macOS 12
	case "freebsd":
		return major >= 13
	}
	return false
}

func hostedBuildEligible(s ConfigSettings) bool {
	return hostedBuildSHA256 != "" && s.hosted() && s.Protocol == "https" && s.VerifyTLS &&
		!s.SkipSelfUpdate && os.Getenv("SKIP_UPDATES") != "true" && s.ReleaseURL == ""
}

// Call only after a successful verified inventory and an exact version match.
func installHostedBuild(platform string, releases *http.Client, destination string) error {
	if !hostedBuildEligible(config.Config()) {
		return nil
	}
	kernel, err := runner.Run("uname", "-r")
	if err != nil || !hostedBuildSupported(platform, kernel) {
		return nil
	}
	digest, err := hex.DecodeString(hostedBuildSHA256)
	if err != nil || len(digest) != sha256.Size {
		return errors.New("invalid hosted build pin")
	}
	// A proxy may only support classical TLS. Do not download a full
	// executable on every scheduled run if the probe cannot succeed.
	retry := destination + ".hosted-attempt"
	if last, err := os.Stat(retry); err == nil && time.Since(last.ModTime()) < 6*time.Hour && !last.ModTime().After(time.Now()) {
		return nil
	}
	marker, err := os.CreateTemp(filepath.Dir(destination), ".hosted-attempt-*")
	if err != nil {
		return err
	}
	defer os.Remove(marker.Name())
	if err := marker.Close(); err != nil {
		return err
	}
	if err := os.Rename(marker.Name(), retry); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), httpTimeout)
	defer cancel()
	url := agentReleaseURL + "/hosted/" + hostedBuildSHA256 + "/sysward"
	_, err = installPinnedBuild(ctx, releases, url, destination, CurrentVersion(), digest,
		func(ctx context.Context, path string, version int64) error {
			verify := verifyAgentVersion
			if platform == "darwin" {
				verify = verifyMacOSAgent
			}
			if err := verify(ctx, path, version); err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if exec.CommandContext(ctx, path, "-probe-hosted").Run() != nil {
				return errors.New("candidate failed the verified hosted TLS probe")
			}
			// Save the known working build in the same directory. If
			// the filesystem cannot retain it, skip this promotion.
			backup := destination + ".compatible"
			if err := os.Remove(backup); err != nil && !os.IsNotExist(err) {
				return err
			}
			return os.Link(destination, backup)
		})
	if err == nil {
		os.Remove(retry)
	}
	return err
}

// The candidate runs this without reading local credentials or starting jobs.
func probeStandardHosted() bool {
	a := &Agent{}
	a.applyConfig(ConfigSettings{Host: hostedAPI, Protocol: "https"})
	client := GetHttpClient()
	client.Timeout = 8 * time.Second
	response, err := client.Head("https://" + hostedAPI + "/api/v1/agent")
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode < 500 && response.StatusCode/100 != 3 && response.TLS != nil &&
		len(response.TLS.VerifiedChains) > 0 && observedTLS(response.TLS) == "hybrid"
}
