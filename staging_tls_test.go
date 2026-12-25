//go:build stagingpilot && go1.24

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPilotHTTPS(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	signer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ca := &x509.Certificate{
		SerialNumber: big.NewInt(10), Subject: pkix.Name{CommonName: "staging lab issuer"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		PermittedDNSDomainsCritical: true, PermittedDNSDomains: []string{pilotHost},
	}
	for _, cidr := range []string{"0.0.0.0/0", "::/0"} {
		_, network, err := net.ParseCIDR(cidr)
		require.NoError(t, err)
		ca.ExcludedIPRanges = append(ca.ExcludedIPRanges, network)
	}
	raw, err := x509.CreateCertificate(rand.Reader, ca, ca, &signer.PublicKey, signer)
	require.NoError(t, err)
	ca, err = x509.ParseCertificate(raw)
	require.NoError(t, err)
	der, err := x509.CreateRevocationList(rand.Reader, &x509.RevocationList{
		Number: big.NewInt(1), ThisUpdate: now, NextUpdate: now.Add(time.Hour),
		RevokedCertificateEntries: []x509.RevocationListEntry{{SerialNumber: big.NewInt(3), RevocationTime: now}},
	}, ca, signer)
	require.NoError(t, err)
	for _, at := range []time.Time{now.Add(-time.Minute), now.Add(20 * time.Minute), now.Add(time.Hour)} {
		_, err = pilotTLS(ca, der, at)
		require.Error(t, err)
	}
	damaged := append([]byte(nil), der...)
	damaged[len(damaged)-1] ^= 1
	_, err = pilotTLS(ca, damaged, now)
	require.Error(t, err)
	cfg, err := pilotTLS(ca, der, now)
	require.NoError(t, err)
	require.False(t, cfg.InsecureSkipVerify)
	old := config
	defer func() { config = old }()
	config = SyswardConfig{AgentConfig: ConfigSettings{Host: pilotHost, Protocol: "https"}}
	for _, tc := range []struct {
		name         string
		serial       int64
		dns, url     string
		status, want int
	}{
		{"initial", 1, pilotHost, pilotList, 200, 1},
		{"rotation", 2, pilotHost, pilotList, 200, 1},
		{"revoked", 3, pilotHost, pilotList, 200, 0},
		{"hostname", 4, "wrong." + pilotHost, pilotList, 200, 0},
		{"wrong list", 5, pilotHost, pilotList + ".other", 200, 0},
		{"redirect", 6, pilotHost, pilotList, 307, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			require.NoError(t, err)
			cert, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
				SerialNumber: big.NewInt(tc.serial), DNSNames: []string{tc.dns}, CRLDistributionPoints: []string{tc.url},
				NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			}, ca, &key.PublicKey, signer)
			require.NoError(t, err)
			var calls atomic.Int32
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.RequestURI != "/api/v1/agent" || r.Header.Get("x-sysward-api-key") != "fixture" || r.Host != pilotHost {
					t.Error("unexpected request or credential placement")
				}
				if tc.status == 307 {
					w.Header().Set("Location", "/other")
				}
				w.WriteHeader(tc.status)
			}))
			srv.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{cert}, PrivateKey: key}}}
			srv.StartTLS()
			defer srv.Close()
			tr := &http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true,
				DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
				}}
			err = pilotReport(tr, "fixture", AgentData{})
			if tc.want == 1 && tc.status == 200 {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
			require.Equal(t, tc.want, int(calls.Load()))
		})
	}
}

type listTransport func(*http.Request) (*http.Response, error)

func (fn listTransport) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func TestPilotListTransport(t *testing.T) {
	for _, tc := range []struct {
		code  int
		media string
		size  int
		ok    bool
	}{
		{200, "application/pkix-crl", 2, true}, {302, "application/pkix-crl", 2, false},
		{200, "text/html", 2, false}, {200, "application/pkix-crl", 0, false}, {200, "application/pkix-crl", 1<<20 + 1, false},
	} {
		calls := 0
		_, err := readPilotList(listTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			require.Equal(t, pilotList, req.URL.String())
			require.Empty(t, req.Header.Get("x-sysward-api-key"))
			return &http.Response{StatusCode: tc.code, Header: http.Header{"Location": {"/untrusted"}, "Content-Type": {tc.media}},
				Body: io.NopCloser(strings.NewReader(strings.Repeat("x", tc.size)))}, nil
		}))
		require.Equal(t, 1, calls)
		require.Equal(t, tc.ok, err == nil)
	}
}
