//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// Observe every outbound request, including any retry after a failed handshake.
type applianceTransport struct {
	http.RoundTripper
	t        *testing.T
	scheme   string
	attempts int32
}

func (tr *applianceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme != tr.scheme {
		tr.t.Errorf("unexpected protocol %s", r.URL.Scheme)
	}
	atomic.AddInt32(&tr.attempts, 1)
	return tr.RoundTripper.RoundTrip(r)
}

func TestApplianceWithoutCertificate(t *testing.T) {
	oldConfig, oldReader := config, fileReader
	defer func() { config, fileReader = oldConfig, oldReader }()
	t.Setenv("HTTPS_PROXY", "")
	reader := new(MockReader)
	reader.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	reader.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("test-appliance"), nil)
	fileReader = reader

	for _, mode := range []string{"http", "https-no-certificate", "https-to-http"} {
		t.Run(mode, func(t *testing.T) {
			var reports, jobs, posts, hellos int32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode != "http" || r.TLS != nil {
					t.Error("a failed TLS connection delivered application data")
				}
				switch r.URL.Path {
				case "/api/v1/agent":
					var data AgentData
					if err := json.NewDecoder(r.Body).Decode(&data); err != nil {
						t.Error(err)
					}
					if atomic.AddInt32(&reports, 1) == 2 && (data.Crypto == nil || data.Crypto.AgentTLS != "http" || data.Crypto.CertStatus != "http") {
						t.Error("plain HTTP was misclassified")
					}
				case "/api/v1/jobs":
					atomic.AddInt32(&jobs, 1)
					io.WriteString(w, "[]")
				case "/api/v1/postback":
					atomic.AddInt32(&posts, 1)
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			srv.Config.ErrorLog = log.New(io.Discard, "", 0)
			scheme := "https"
			if mode == "http" {
				scheme = "http"
			}
			if mode == "https-no-certificate" {
				// StartTLS injects a test certificate by default. Select an empty
				// server configuration for every ClientHello instead.
				srv.TLS = &tls.Config{GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
					atomic.AddInt32(&hellos, 1)
					return &tls.Config{}, nil
				}}
				srv.StartTLS()
			} else {
				srv.Start()
			}
			defer srv.Close()
			config = SyswardConfig{AgentConfig: ConfigSettings{Protocol: scheme, Host: srv.Listener.Addr().String(), ApiKey: "fake-appliance-key"}}
			client := GetHttpClient()
			defer client.Transport.(*http.Transport).CloseIdleConnections()
			tr := &applianceTransport{RoundTripper: client.Transport, t: t, scheme: scheme}
			client.Transport = tr
			// A failed poll must clear the previous connection's trust result.
			previous := make(chan string, 1)
			previous <- "trusted"
			obs := jobObservation{transport: "hybrid", result: previous}
			a := SyswardApi{httpClient: client, observation: &obs}
			registration := a.CheckIn(AgentData{})
			response := a.GetJobs()
			a.JobPostBack(Job{JobId: 1})
			report := a.CheckIn(AgentData{Crypto: &CryptoInventory{AgentTLS: obs.transport, CertStatus: obs.certificateStatus()}})
			if n := atomic.LoadInt32(&tr.attempts); n != 4 {
				t.Fatalf("expected four requests, got %d", n)
			}
			if mode == "http" {
				if registration != nil || report != nil || response != "[]" || atomic.LoadInt32(&reports) != 2 || atomic.LoadInt32(&jobs) != 1 || atomic.LoadInt32(&posts) != 1 {
					t.Fatal("explicit HTTP did not complete the agent cycle")
				}
				return
			}
			if registration == nil || report == nil || response != "" || obs.result != nil || obs.transport != "" {
				t.Fatal("failed HTTPS reported success or stale evidence")
			}
			if strings.Contains(registration.Error(), "fake-appliance-key") || strings.Contains(report.Error(), "fake-appliance-key") {
				t.Fatal("check-in error exposed the key")
			}
			if mode == "https-no-certificate" && atomic.LoadInt32(&hellos) != 4 {
				t.Fatal("expected four failed TLS handshakes")
			}
		})
	}
}
