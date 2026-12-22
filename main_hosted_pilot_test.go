//go:build hostedpilot && linux && go1.26

package main

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestPilotOptIn(t *testing.T) {
	for _, args := range [][]string{nil, {"-install"}, {"-unregister"}, {"-probe", "extra"}, {"-run-on", ""}, {"-run-on", "wrong/name"}} {
		if err := runPilot(args); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	valid := ConfigSettings{Protocol: "https", Host: "sysward.com", ApiKey: "test"}
	if err := validatePilot(valid); err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"", "example.com", "appliance.sysward.com", "staging.sysward.com", "sysward.com.example", "sysward.com:443", "sysward.com@other.example", "sysward.com/path", "sysward.com."} {
		candidate := valid
		candidate.Host = host
		if validatePilot(candidate) == nil {
			t.Errorf("accepted %q", host)
		}
	}
	missing := valid
	missing.ApiKey = " "
	plain := valid
	plain.Protocol = "http"
	if validatePilot(missing) == nil || validatePilot(plain) == nil {
		t.Fatal("accepted missing credentials or HTTP")
	}
}

func TestPilotVerifiedGroups(t *testing.T) {
	oldAgent, oldAPI, oldRunner, oldReader, oldWriter := agent, api, runner, fileReader, fileWriter
	defer func() { agent, api, runner, fileReader, fileWriter = oldAgent, oldAPI, oldRunner, oldReader, oldWriter }()
	t.Setenv("HTTPS_PROXY", "")
	for _, tc := range []struct {
		curve  tls.CurveID
		result string
	}{
		{tls.X25519MLKEM768, "hybrid"}, {tls.X25519, "classical"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.WriteString(w, "[]")
			}))
			s.TLS = &tls.Config{CurvePreferences: []tls.CurveID{tc.curve}}
			s.StartTLS()
			defer s.Close()
			a := NewAgent()
			client := a.api.(SyswardApi).httpClient
			defer client.CloseIdleConnections()
			policy := client.Transport.(*http.Transport).TLSClientConfig
			if policy.InsecureSkipVerify || policy.MinVersion < tls.VersionTLS12 {
				t.Fatal("pilot startup client does not require verified TLS")
			}
			roots := x509.NewCertPool()
			roots.AddCert(s.Certificate())
			policy.RootCAs = roots
			resp, err := client.Get(s.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if len(resp.TLS.VerifiedChains) == 0 || resp.TLS.CurveID != tc.curve || observedTLS(resp.TLS) != tc.result {
				t.Fatalf("unexpected group %v", resp.TLS.CurveID)
			}
		})
	}
}

func TestPilotRejectsInvalidPeers(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	for _, mode := range []string{"unknown_authority", "hostname_mismatch", "expired", "not_yet_valid"} {
		t.Run(mode, func(t *testing.T) {
			cert, roots := applianceCertificate(t, mode)
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("sent a request to an invalid peer") }))
			s.Config.ErrorLog = log.New(io.Discard, "", 0)
			s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			s.StartTLS()
			defer s.Close()
			c := GetHttpClient()
			defer c.CloseIdleConnections()
			c.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
			if resp, err := c.Get(s.URL); err == nil {
				resp.Body.Close()
				t.Fatal("invalid certificate accepted")
			}
		})
	}
}

func TestPilotDoesNotFollowRedirects(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "")
	var count atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1) }))
	defer target.Close()
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer source.Close()
	client := GetHttpClient()
	defer client.CloseIdleConnections()
	roots := x509.NewCertPool()
	roots.AddCert(source.Certificate())
	client.Transport.(*http.Transport).TLSClientConfig.RootCAs = roots
	resp, err := client.Post(source.URL, "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect || count.Load() != 1 {
		t.Fatal("pilot followed a redirect")
	}
}

func TestPilotHonorsProxyFailure(t *testing.T) {
	// A rejected CONNECT must not send API credentials or fall back to a direct request.
	var requests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodConnect || r.RequestURI != "sysward.com:443" {
			t.Error("unexpected proxy request")
		}
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	t.Setenv("HTTPS_PROXY", proxy.URL)
	client := GetHttpClient()
	defer client.CloseIdleConnections()
	if resp, err := client.Get("https://sysward.com/api/v1/jobs?api_key=test"); err == nil {
		resp.Body.Close()
		t.Fatal("proxy rejection did not stop the request")
	}
	if requests.Load() != 1 {
		t.Fatal("unexpected proxy request count")
	}
}
