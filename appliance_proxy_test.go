//go:build !hostedpilot && go1.26

package main

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// Only accept CONNECT to this test's loopback listener. The proxy never
// terminates TLS, inspects the payload, or dials a caller-supplied address.
func applianceProxy(t *testing.T, target string, reject bool) *atomic.Int32 {
	t.Helper()
	return connectProxy(t, target, target, reject)
}

func connectProxy(t *testing.T, authority, target string, reject bool) *atomic.Int32 {
	t.Helper()
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.RequestURI != authority || r.Header.Get("X-Sysward-Uid") != "" {
			t.Error("unexpected request outside the TLS tunnel")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		connects.Add(1)
		if reject {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		upstream, err := net.DialTimeout("tcp", target, 2*time.Second)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		deadline := time.Now().Add(10 * time.Second)
		client.SetDeadline(deadline)
		upstream.SetDeadline(deadline)
		io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		done := make(chan struct{})
		go func() {
			io.Copy(upstream, buf)
			upstream.Close()
			close(done)
		}()
		io.Copy(client, upstream)
		client.Close()
		<-done
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	return &connects
}

func TestVerifiedApplianceProxy(t *testing.T) {
	t.Setenv("GODEBUG", os.Getenv("GODEBUG")+",tlsmlkem=1")
	verifyProxy(t, false)
}

func TestHostedStandardProxy(t *testing.T) {
	verifyProxy(t, true)
}

func verifyProxy(t *testing.T, hosted bool) {
	oldConfig, oldAPI, oldReader := config, api, fileReader
	t.Cleanup(func() { config, api, fileReader = oldConfig, oldAPI, oldReader })
	reader := new(MockReader)
	reader.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	reader.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("test-uid"), nil)
	fileReader = reader
	for _, tc := range []struct {
		name       string
		version    uint16
		group      tls.CurveID
		cert, want string
	}{
		{"hybrid", tls.VersionTLS13, tls.X25519MLKEM768, "trusted", "hybrid"},
		{"classical", tls.VersionTLS13, tls.X25519, "trusted", "classical"},
		{"tls12", tls.VersionTLS12, tls.CurveP256, "trusted", "classical"},
		{"untrusted", tls.VersionTLS13, tls.X25519MLKEM768, "unknown_authority", ""},
		{"expired", tls.VersionTLS13, tls.X25519MLKEM768, "expired", ""},
		{"wrong-name", tls.VersionTLS13, tls.X25519MLKEM768, "hostname_mismatch", ""},
		{"no-cert", tls.VersionTLS13, tls.X25519MLKEM768, "missing", ""},
		{"proxy-denied", tls.VersionTLS13, tls.X25519MLKEM768, "trusted", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var reports, polls, posts atomic.Int32
			s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.want == "" || r.TLS == nil || r.TLS.Version != tc.version || r.TLS.CurveID != tc.group {
					t.Error("unexpected API request or negotiated TLS parameters")
					return
				}
				switch r.URL.Path {
				case "/api/v1/agent":
					var report AgentData
					if json.NewDecoder(r.Body).Decode(&report) != nil {
						t.Error("invalid inventory")
					}
					if reports.Add(1) == 2 && (report.Crypto == nil || report.Crypto.AgentTLS != tc.want || report.Crypto.CertStatus != "trusted") {
						t.Error("inventory did not describe the verified job connection")
					}
				case "/api/v1/jobs":
					polls.Add(1)
					io.WriteString(w, "[]")
				case "/api/v1/postback":
					posts.Add(1)
				default:
					t.Error("unexpected API path")
				}
			}))
			cert, roots := applianceCertificate(t, tc.cert)
			s.Config.ErrorLog = log.New(io.Discard, "", 0)
			s.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tc.version,
				MaxVersion: tc.version, CurvePreferences: []tls.CurveID{tc.group}}
			if tc.group == tls.X25519MLKEM768 {
				// Offer a classical alternative as a real hybrid appliance does.
				s.TLS.CurvePreferences = append(s.TLS.CurvePreferences, tls.X25519)
			}
			var hellos atomic.Int32
			s.TLS.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
				hellos.Add(1)
				if tc.cert == "missing" {
					return &tls.Config{}, nil
				}
				return nil, nil
			}
			s.StartTLS()
			defer s.Close()
			host := s.Listener.Addr().String()
			authority := host
			if hosted {
				host = hostedAPI
				authority = host + ":443"
			}
			connects := connectProxy(t, authority, s.Listener.Addr().String(), tc.name == "proxy-denied")
			a := &Agent{}
			a.applyConfig(ConfigSettings{Host: host, Protocol: "http", VerifyTLS: !hosted, ApiKey: "test-only"})
			client := a.api.(SyswardApi).httpClient
			defer client.CloseIdleConnections()
			policy := client.Transport.(*http.Transport).TLSClientConfig
			if policy.InsecureSkipVerify || policy.MinVersion < tls.VersionTLS12 {
				t.Fatal("verified client did not require trusted TLS 1.2 or later")
			}
			policy.RootCAs = roots
			first := a.api.CheckIn(AgentData{})
			jobs := a.api.GetJobs()
			a.api.JobPostBack(Job{JobId: 1})
			observation := CryptoInventory{AgentTLS: a.observation.transport, CertStatus: a.observation.certificateStatus()}
			last := a.api.CheckIn(AgentData{Crypto: &observation})
			if tc.want == "" {
				wantHellos := int32(4)
				if tc.name == "proxy-denied" {
					wantHellos = 0
				}
				if connects.Load() != 4 || hellos.Load() != wantHellos {
					t.Fatal("unexpected number of CONNECT attempts or TLS handshakes")
				}
				if first == nil || last == nil || jobs != "" || observation != (CryptoInventory{}) {
					t.Fatal("failed tunnel allowed a request, retry or unverified evidence")
				}
				return
			}
			if first != nil || last != nil || jobs != "[]" || connects.Load() == 0 ||
				reports.Load() != 2 || polls.Load() != 1 || posts.Load() != 1 {
				t.Fatalf("incomplete proxied cycle: first=%v last=%v", first, last)
			}
		})
	}
}
