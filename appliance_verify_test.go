//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestApplianceVerificationOptIn(t *testing.T) {
	previous, previousAPI, previousReader := config, api, fileReader
	t.Cleanup(func() { config, api, fileReader = previous, previousAPI, previousReader })
	t.Setenv("HTTPS_PROXY", "")
	reader := new(MockReader)
	reader.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	reader.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("test-uid"), nil)
	fileReader = reader
	a := &Agent{}
	for _, raw := range []string{`{"protocol":"http"}`, `{"protocol":"http","verify_tls":false}`} {
		var settings ConfigSettings
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			t.Fatal(err)
		}
		a.applyConfig(settings)
		tr := a.api.(SyswardApi).httpClient.Transport.(*http.Transport)
		if config.Config().Protocol != "http" || tr.TLSClientConfig.InsecureSkipVerify != (runtime.GOOS != "darwin") {
			t.Fatal("legacy protocol or certificate policy changed")
		}
	}

	var requests, redirects int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&redirects, 1)
	}))
	defer dest.Close()
	cert, roots := applianceCertificate(t, "trusted")
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
		if r.URL.Path == "/api/v1/jobs" {
			http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
			return
		}
		io.WriteString(w, "{}")
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	s.StartTLS()
	defer s.Close()

	var optIn ConfigSettings
	if err := json.Unmarshal([]byte(`{"protocol":"http","verify_tls":true,"api_key":"dummy"}`), &optIn); err != nil {
		t.Fatal(err)
	}
	optIn.Host = s.Listener.Addr().String()
	a.applyConfig(optIn)
	if config.Config().Protocol != "https" {
		t.Fatal("opt-in permitted plaintext")
	}
	client := a.api.(SyswardApi).httpClient
	defer client.CloseIdleConnections()
	// The root is absent at first. No API path may reach the handler.
	PingApi()
	if err := api.CheckIn(AgentData{}); err == nil {
		t.Fatal("accepted an untrusted server")
	}
	if api.GetJobs() != "" {
		t.Fatal("accepted an untrusted job response")
	}
	api.JobPostBack(Job{JobId: 1})
	if err := UnregisterAgent(); err == nil {
		t.Fatal("unregister accepted an untrusted server")
	}
	if atomic.LoadInt32(&requests) != 0 {
		t.Fatal("an untrusted server received a request")
	}

	// Create a fresh transport before installing the test CA.
	a.applyConfig(optIn)
	trusted := a.api.(SyswardApi).httpClient
	defer trusted.CloseIdleConnections()
	trusted.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	if err := api.CheckIn(AgentData{}); err != nil {
		t.Fatal(err)
	}
	if api.GetJobs() != "" || a.observation.transport != "" || a.observation.result != nil {
		t.Fatal("accepted redirect as a verified poll")
	}
	api.JobPostBack(Job{JobId: 1})
	if atomic.LoadInt32(&requests) != 3 || atomic.LoadInt32(&redirects) != 0 {
		t.Fatal("unexpected request count or downgrade")
	}
}
