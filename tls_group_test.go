//go:build go1.26

package main

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestAgentNegotiation(t *testing.T) {
	oldReader := fileReader
	defer func() { fileReader = oldReader }()
	f := new(MockReader)
	f.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	f.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("pilot"), nil)
	fileReader = f
	old := config
	defer func() { config = old }()
	t.Setenv("HTTPS_PROXY", "")
	for _, want := range []string{"hybrid", "classical"} {
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("[]")) }))
		if want == "classical" {
			s.TLS = &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519}}
		}
		s.StartTLS()
		defer s.Close()
		config = SyswardConfig{AgentConfig: ConfigSettings{Host: "sysward.com"}}
		client := GetHttpClient()
		if resp, err := client.Get(s.URL); err == nil {
			resp.Body.Close()
			t.Fatal("accepted untrusted server")
		}
		roots := x509.NewCertPool()
		roots.AddCert(s.Certificate())
		config = SyswardConfig{AgentConfig: ConfigSettings{Host: s.Listener.Addr().String(), Protocol: "https", VerifyTLS: true}}
		client = GetHttpClient()
		client.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
		var mode string
		api := SyswardApi{httpClient: client, jobTLS: &mode}
		if jobs := api.GetJobs(); jobs != "[]" || mode != want {
			t.Fatalf("jobs %q, exchange %q, want %q", jobs, mode, want)
		}
		resp, err := client.Get(s.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got := observedTLS(resp.TLS); got != want {
			t.Errorf("got %s (%v), want %s", got, resp.TLS.CurveID, want)
		}
	}
	if observedTLS(nil) != "http" || observedTLS(&tls.ConnectionState{}) != "unverified" {
		t.Fatal("unverified connection")
	}
}

// Exercise the real transport without sending credentials or creating a host.
func TestHostedAgentTLS(t *testing.T) {
	if os.Getenv("SYSWARD_PUBLIC_TLS_TEST") != "1" {
		t.Skip("public endpoint test disabled")
	}
	old := config
	defer func() { config = old }()
	config = SyswardConfig{AgentConfig: ConfigSettings{Host: "sysward.com", Protocol: "https"}}
	client := GetHttpClient()
	resp, err := client.Head("https://sysward.com/api/v1/agent")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if got := observedTLS(resp.TLS); got != "hybrid" {
		t.Fatalf("hosted API negotiated %q", got)
	}
	t.Logf("Hosted API: %s, %s, HTTP %d", tls.VersionName(resp.TLS.Version), resp.TLS.CurveID, resp.StatusCode)
}
