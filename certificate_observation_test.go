package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The leaf is self-signed unless issued by a private CA. Its name and dates
// can be wrong even when the local trust store contains the private CA.
func applianceCertificate(t *testing.T, mode string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	leaf := &x509.Certificate{Subject: pkix.Name{CommonName: "Test appliance"}, SerialNumber: big.NewInt(2), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leaf.DNSNames = []string{hostedAPI}
	switch mode {
	case "expired":
		leaf.NotAfter = now.Add(-time.Minute)
	case "not_yet_valid":
		leaf.NotBefore = now.Add(time.Minute)
	case "hostname_mismatch":
		leaf.IPAddresses = nil
		leaf.DNSNames = []string{"wrong.invalid"}
	}
	roots := x509.NewCertPool()
	parent := leaf
	signer := key
	if mode != "unknown_authority" {
		signer, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ca := &x509.Certificate{Subject: pkix.Name{CommonName: "Test appliance CA"}, SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
		der, err := x509.CreateCertificate(rand.Reader, ca, ca, &signer.PublicKey, signer)
		if err != nil {
			t.Fatal(err)
		}
		parent, err = x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		roots.AddCert(parent)
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, parent, &key.PublicKey, signer)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	chain := [][]byte{der}
	if parent != leaf {
		// Sending the issuer must never add it to the client's trusted roots.
		chain = append(chain, parent.Raw)
	}
	return tls.Certificate{Certificate: chain, Leaf: cert, PrivateKey: key}, roots
}

func TestApplianceCertificateCompatibility(t *testing.T) {
	oldConfig, oldReader := config, fileReader
	defer func() { config, fileReader = oldConfig, oldReader }()
	t.Setenv("HTTPS_PROXY", "")
	r := new(MockReader)
	r.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	r.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("appliance-test"), nil)
	fileReader = r
	for _, mode := range []string{"unknown_authority", "expired", "not_yet_valid", "hostname_mismatch", "trusted"} {
		t.Run(mode, func(t *testing.T) {
			cert, roots := applianceCertificate(t, mode)
			if got := checkCertificate("127.0.0.1", []*x509.Certificate{cert.Leaf}, roots, time.Now()); got != mode {
				t.Fatalf("validation status %q", got)
			}
			var jobs, posts, checkins int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v1/jobs":
					atomic.AddInt32(&jobs, 1)
					io.WriteString(w, "[]")
				case "/api/v1/postback":
					atomic.AddInt32(&posts, 1)
				case "/api/v1/agent":
					atomic.AddInt32(&checkins, 1)
					body, err := io.ReadAll(r.Body)
					if err != nil || !json.Valid(body) || strings.Contains(string(body), "wrong.invalid") {
						t.Error("invalid or private check-in data")
					}
				default:
					t.Errorf("unexpected request %q", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			server.Config.ErrorLog = log.New(io.Discard, "", 0)
			server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
			server.StartTLS()
			defer server.Close()
			config = SyswardConfig{AgentConfig: ConfigSettings{Protocol: "https", Host: server.Listener.Addr().String()}}
			client := GetHttpClient()
			defer client.CloseIdleConnections()
			transport := client.Transport.(*http.Transport)
			if transport.TLSClientConfig.InsecureSkipVerify != (runtime.GOOS != "darwin" && !hostedPilot) {
				t.Fatal("client trust default changed")
			}
			// Simulate the existing Linux transport even on macOS test runners.
			transport.TLSClientConfig.InsecureSkipVerify = true
			var obs jobObservation
			a := SyswardApi{httpClient: client, observation: &obs}
			if err := a.CheckIn(AgentData{}); err != nil {
				t.Fatal(err)
			}
			if got := a.GetJobs(); got != "[]" || obs.transport != "unverified" {
				t.Fatalf("job response %q; TLS %q", got, obs.transport)
			}
			a.JobPostBack(Job{JobId: 1})
			var result string
			select {
			case result = <-obs.result:
			case <-time.After(5 * time.Second):
				t.Fatal("certificate observation missing")
			}
			// This client does not have the private CA in its system roots.
			want := mode
			if mode == "trusted" {
				want = "unknown_authority"
			}
			if result != want {
				t.Fatalf("result %q, want %q", result, want)
			}
			if err := a.CheckIn(AgentData{Crypto: &CryptoInventory{AgentTLS: obs.transport, CertStatus: result}}); err != nil {
				t.Fatal(err)
			}
			if atomic.LoadInt32(&jobs) != 1 || atomic.LoadInt32(&posts) != 1 || atomic.LoadInt32(&checkins) != 2 {
				t.Fatal("request count changed")
			}
			// A client that already requires verification must never retry insecurely.
			strict := GetHttpClient()
			defer strict.CloseIdleConnections()
			strict.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: roots}
			a.httpClient = strict
			registration := a.CheckIn(AgentData{})
			got := a.GetJobs()
			a.JobPostBack(Job{JobId: 1})
			report := a.CheckIn(AgentData{})
			if mode == "trusted" {
				if registration != nil || report != nil || got != "[]" || obs.certificateStatus() != "trusted" {
					t.Fatal("private CA failed")
				}
				if atomic.LoadInt32(&jobs) != 2 || atomic.LoadInt32(&posts) != 2 || atomic.LoadInt32(&checkins) != 4 {
					t.Fatal("incomplete agent cycle with trusted private CA")
				}
			} else {
				if registration == nil || report == nil || got != "" || obs.result != nil || obs.transport != "" {
					t.Fatal("strict client accepted invalid peer or reused an earlier observation")
				}
				if atomic.LoadInt32(&jobs) != 1 || atomic.LoadInt32(&posts) != 1 || atomic.LoadInt32(&checkins) != 2 {
					t.Fatal("strict client delivered a request after certificate failure")
				}
			}
		})
	}
}

func TestObservationDoesNotWaitForTrustStore(t *testing.T) {
	pending := make(chan string, 1)
	obs := jobObservation{result: pending}
	done := make(chan string, 1)
	go func() { done <- obs.certificateStatus() }()
	select {
	case got := <-done:
		if got != "" {
			t.Fatal("invented a certificate result")
		}
	case <-time.After(time.Second):
		t.Fatal("check-in waited for observation")
	}
	obs.observeCertificate("appliance.invalid", nil)
	pending <- "trusted"
	if obs.certificateStatus() != "http" {
		t.Fatal("previous result leaked into HTTP check-in")
	}
}

func TestCertificateObservationLimits(t *testing.T) {
	var obs jobObservation
	obs.observeCertificate("server.invalid", &tls.ConnectionState{PeerCertificates: make([]*x509.Certificate, maxObservedCertificates+1)})
	if obs.result != nil {
		t.Fatal("unexpected result for oversized chain")
	}
	if got := certificateLabel(x509.SystemRootsError{}, time.Now()); got != "no_roots" {
		t.Fatal(got)
	}
	if got := certificateLabel(x509.CertificateInvalidError{Reason: x509.IncompatibleUsage}, time.Now()); got != "invalid" {
		t.Fatal(got)
	}
}

func TestRedirectedJobDoesNotReportCertificate(t *testing.T) {
	oldConfig, oldReader := config, fileReader
	defer func() { config, fileReader = oldConfig, oldReader }()
	r := new(MockReader)
	r.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	r.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("redirect-test"), nil)
	fileReader = r
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/jobs" {
			http.Redirect(w, r, "/redirected", http.StatusFound)
			return
		}
		io.WriteString(w, "[]")
	}))
	defer server.Close()
	config = SyswardConfig{AgentConfig: ConfigSettings{Host: server.Listener.Addr().String(), Protocol: "http"}}
	var obs jobObservation
	a := SyswardApi{httpClient: *server.Client(), observation: &obs}
	if got := a.GetJobs(); got != "[]" || obs.result != nil {
		t.Fatalf("redirect response %q, result %v", got, obs.result)
	}
}
