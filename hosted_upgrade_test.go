//go:build !hostedpilot

package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostedStandardPlatform(t *testing.T) {
	for _, tc := range []struct {
		os, kernel string
		want       bool
	}{
		{"linux", "2.6.32", false}, {"linux", "3.1.6", false}, {"linux", "3.2.0-4", true},
		{"linux", "6.12.1", true}, {"linux", "6.invalid", false}, {"linux", "", false},
		{"freebsd", "12.4-RELEASE", false}, {"freebsd", "14.2-RELEASE", true},
		{"openbsd", "8.0", false}, {"darwin", "20.6.0", false}, {"darwin", "21.0.0", true},
	} {
		if hostedBuildSupported(tc.os, tc.kernel) != tc.want {
			t.Errorf("wrong build for %s %s", tc.os, tc.kernel)
		}
	}
}

type hostedTransport func(*http.Request) (*http.Response, error)

func (f hostedTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestHostedStandardPromotion(t *testing.T) {
	oldConfig, oldRunner, oldPin := config, runner, hostedBuildSHA256
	t.Cleanup(func() { config, runner, hostedBuildSHA256 = oldConfig, oldRunner, oldPin })
	t.Setenv("SKIP_UPDATES", "false")
	r := new(MockRunner)
	r.On("Run", "uname", []string{"-r"}).Return("5.15.0", nil)
	runner = r
	s := ConfigSettings{Host: hostedAPI, Protocol: "https", VerifyTLS: true}
	config = SyswardConfig{AgentConfig: s}
	for _, tc := range []string{"success", "wrong-pin", "bad-version", "failed-probe", "bad-pin-format"} {
		t.Run(tc, func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, "sysward")
			if err := os.WriteFile(dest, []byte("working"), 0700); err != nil {
				t.Fatal(err)
			}
			exit := "0"
			version := CurrentVersion()
			if tc == "bad-version" {
				version++
			}
			if tc == "failed-probe" {
				exit = "1"
			}
			candidate := fmt.Sprintf("#!/bin/sh\ncase $1 in\n-version) echo SysWard Agent v%d;;\n-probe-hosted) exit %s;;\n*) exit 2;;\nesac\n", version, exit)
			hostedBuildSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(candidate)))
			if tc == "wrong-pin" {
				candidate += "\n"
			}
			if tc == "bad-pin-format" {
				hostedBuildSHA256 = "bad"
			}
			requests := 0
			client := &http.Client{Transport: hostedTransport(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.URL.String() != agentReleaseURL+"/hosted/"+hostedBuildSHA256+"/sysward" || r.Method != "GET" || r.Header.Get("Authorization") != "" {
					t.Fatal("invalid build request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(candidate))}, nil
			})}
			err := installHostedBuild("linux", client, dest)
			got, readErr := os.ReadFile(dest)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc == "success" {
				backup, e := os.ReadFile(dest + ".compatible")
				if err != nil || string(got) != candidate || e != nil || string(backup) != "working" {
					t.Fatalf("installation or backup failed: %v", err)
				}
			} else {
				if err == nil || string(got) != "working" {
					t.Fatal("unsafe replacement")
				}
				if tc == "bad-pin-format" {
					if requests != 0 {
						t.Fatal("requested invalid pin")
					}
				} else if installHostedBuild("linux", client, dest) != nil || requests != 1 {
					t.Fatal("download repeated on the next run")
				}
			}
		})
	}
	hostedBuildSHA256 = strings.Repeat("0", 64)
	if !hostedBuildEligible(s) {
		t.Fatal("hosted client ineligible")
	}
	for _, change := range []func(*ConfigSettings){
		func(c *ConfigSettings) { c.Host = "appliance" },
		func(c *ConfigSettings) { c.ReleaseURL = "https://mirror.invalid" },
		func(c *ConfigSettings) { c.SkipSelfUpdate = true },
		func(c *ConfigSettings) { c.VerifyTLS = false },
		func(c *ConfigSettings) { c.Protocol = "http" },
	} {
		other := s
		change(&other)
		if hostedBuildEligible(other) {
			t.Fatal("changed a private or pinned installation")
		}
	}
	t.Setenv("SKIP_UPDATES", "true")
	if hostedBuildEligible(s) {
		t.Fatal("ignored SKIP_UPDATES")
	}
	t.Setenv("SKIP_UPDATES", "false")
	hostedBuildSHA256 = ""
	if hostedBuildEligible(s) {
		t.Fatal("modern build would repeatedly update")
	}
}
