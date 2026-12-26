//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestHostedStandardInstallGate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	candidate := "/opt/sysward/bin/.sysward-update-12345"
	calls := 0
	denied := func() bool { calls++; return false }
	if !acceptUpdateVersion("/opt/sysward/bin/sysward", path, denied) || acceptUpdateVersion(candidate, path, denied) {
		t.Fatal("installed query and temporary update must handle absent configuration separately")
	}
	for _, body := range []string{`{"host":"my-appliance","protocol":"http"}`,
		`{"host":"appliance.example","protocol":"https"}`, `{"host":"sysward.com:8443"}`} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		if !acceptUpdateVersion(candidate, path, denied) {
			t.Fatal("blocked an appliance")
		}
	}
	if calls != 0 {
		t.Fatal("contacted the public API for an appliance or version query")
	}
	if err := os.WriteFile(path, []byte(`{"host":"Sysward.com:443","api_key":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if acceptUpdateVersion(candidate, path, denied) || calls != 1 {
		t.Fatal("would replace a working agent after a failed probe")
	}
	if !acceptUpdateVersion(candidate, path, func() bool { return true }) {
		t.Fatal("rejected a verified hosted connection")
	}
}

func TestHostedStandardInstallTransport(t *testing.T) {
	saved, savedAPI := config, api
	t.Cleanup(func() { config, api = saved, savedAPI })
	for _, tc := range []struct {
		name, cert string
		code       int
		want       bool
	}{
		{"trusted", "trusted", 405, true}, {"redirect", "trusted", 301, false}, {"unavailable", "trusted", 503, false},
		{"wrong-name", "hostname_mismatch", 200, false}, {"expired", "expired", 200, false}, {"untrusted", "unknown_authority", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != "HEAD" || r.URL.RequestURI() != "/api/v1/agent" || r.Host != hostedAPI || r.Header.Get("Authorization") != "" || r.Header.Get("X-Sysward-Uid") != "" {
					t.Error("update probe sent unexpected application data")
				}
				w.Header().Set("Location", "/redirect")
				w.WriteHeader(tc.code)
			}))
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			cert, roots := applianceCertificate(t, tc.cert)
			server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MaxVersion: tls.VersionTLS12}
			server.StartTLS()
			defer server.Close()
			t.Setenv("HTTPS_PROXY", "")
			client := hostedProbeClient()
			tr := client.Transport.(*http.Transport)
			tr.TLSClientConfig.RootCAs = roots
			tr.Dial = func(network, addr string) (net.Conn, error) {
				return DefaultDialer.Dial(network, server.Listener.Addr().String())
			}
			if probeHostedConnection(client, false) != tc.want {
				t.Fatal("unexpected initial update decision")
			}
			if probeHostedConnection(client, true) {
				t.Fatal("promoted a non-hybrid connection")
			}
			if tc.cert != "trusted" && requests.Load() != 0 {
				t.Fatal("sent an unverified request")
			}
			if tc.cert == "trusted" && requests.Load() != 2 {
				t.Fatal("followed a redirect or retried")
			}
		})
	}
}
