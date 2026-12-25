//go:build linux && go1.22 && !hostedpilot

package main

import (
	"bytes"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Linux caches system roots on first use. A child test process can trust the
// loopback appliance for both ping clients and the job client without a host change.
func TestVerifiedApplianceUpdate(t *testing.T) {
	if os.Getenv("SYSWARD_TEST_UPDATE_CHILD") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestVerifiedApplianceUpdate$")
		cmd.Env = append(os.Environ(), "SYSWARD_TEST_UPDATE_CHILD=1", "GODEBUG="+os.Getenv("GODEBUG")+",tlsmlkem=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("verified update test: %v\n%s", err, out)
		}
		return
	}
	next := CurrentVersion() + 1
	probe, err := os.ReadFile(buildVersionProbe(t, next))
	if err != nil {
		t.Fatal(err)
	}
	releases := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, next)
		case "/sysward_x86_64":
			w.Write(probe)
		default:
			t.Error("unexpected update request")
			http.NotFound(w, r)
		}
	}))
	defer releases.Close()
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			dir := t.TempDir()
			dest := filepath.Join(dir, "agent")
			if err := os.WriteFile(dest, []byte("old"), 0700); err != nil {
				t.Fatal(err)
			}
			var connects *atomic.Int32
			start := func(handler http.Handler) *httptest.Server {
				s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/api/v1/agent" {
						w.WriteHeader(status)
					}
					handler.ServeHTTP(w, r)
				}))
				file := filepath.Join(dir, "roots.pem")
				root := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})
				if err := os.WriteFile(file, root, 0600); err != nil {
					s.Close()
					t.Fatal(err)
				}
				t.Setenv("SSL_CERT_FILE", file)
				t.Setenv("SSL_CERT_DIR", t.TempDir())
				connects = applianceProxy(t, s.Listener.Addr().String(), false)
				return s
			}
			reportErr := testAgentCycle(t, "linux", releases, dest, nil, start)
			// Both pings use fresh clients. Jobs and inventory can share a tunnel.
			if connects.Load() < 3 {
				t.Fatal("expected the update cycle to use the appliance proxy")
			}
			if status == http.StatusOK && reportErr != nil {
				t.Fatal(reportErr)
			}
			if status == http.StatusServiceUnavailable && (reportErr == nil || !strings.Contains(reportErr.Error(), "503")) {
				t.Fatal("the agent lost the check-in error after updating")
			}
			if installed, err := os.ReadFile(dest); err != nil || !bytes.Equal(installed, probe) {
				t.Fatal("the test agent did not install its update")
			}
		})
	}
}
