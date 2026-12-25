//go:build stagingpilot && go1.24

// The staging probe exists only in an explicitly tagged test executable.
// The ordinary agent never links the pilot endpoint or reads its CA.
package main

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const pilotHost = "staging.sysward.com"
const pilotList = "http://" + pilotHost + "/.well-known/sysward/staging-v1.crl"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && strings.HasPrefix(os.Args[1], "-test.") {
		os.Exit(m.Run())
	}
	if runtime.GOOS != "linux" || len(os.Args) != 2 || os.Args[1] != "--report" {
		fmt.Fprintln(os.Stderr, "Use --report on the Linux staging guest.")
		os.Exit(2)
	}
	if err := runPilot(); err != nil {
		fmt.Fprintln(os.Stderr, "The Linux staging probe failed.")
		os.Exit(1)
	}
	fmt.Println("Linux staging check-in accepted.")
}

func runPilot() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(exe), "staging-ca.pem"))
	if err != nil {
		return err
	}
	block, rest := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return errors.New("expected one public staging certificate")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return err
	}
	key, err := bufio.NewReader(io.LimitReader(os.Stdin, 515)).ReadString('\n')
	if err != nil {
		return err
	}
	key = strings.TrimSuffix(strings.TrimSuffix(key, "\n"), "\r")
	if len(key) < 20 || len(key) > 512 || strings.IndexFunc(key, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return errors.New("invalid staging input")
	}
	NewAgent()
	config = SyswardConfig{AgentConfig: ConfigSettings{Host: pilotHost, Protocol: "https", SkipSelfUpdate: true}}
	info := getOsInformation()
	if info.Hostname != "sysward-ubuntu-22" || info.UID == "" {
		return errors.New("unexpected pilot host")
	}
	inv := cryptoInventory(localCryptoQuery, "")
	transport := &http.Transport{DisableKeepAlives: true}
	der, err := readPilotList(transport)
	if err != nil {
		return err
	}
	cfg, err := pilotTLS(ca, der, time.Now())
	if err != nil {
		return err
	}
	return pilotReport(&http.Transport{TLSClientConfig: cfg, DisableKeepAlives: true, TLSHandshakeTimeout: 10 * time.Second}, key, AgentData{OperatingSystem: info, Crypto: &inv, PackageScanFailed: true})
}

func noPilotRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func readPilotList(transport http.RoundTripper) ([]byte, error) {
	client := http.Client{Transport: transport, Timeout: 10 * time.Second, CheckRedirect: noPilotRedirect}
	resp, err := client.Get(pilotList)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/pkix-crl" {
		return nil, errors.New("unexpected staging list response")
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) == 0 || len(data) > limit {
		return nil, errors.New("invalid staging list size")
	}
	return data, nil
}

func pilotTLS(ca *x509.Certificate, der []byte, now time.Time) (*tls.Config, error) {
	var noIPv4, noIPv6 bool
	for _, network := range ca.ExcludedIPRanges {
		switch network.String() {
		case "0.0.0.0/0":
			noIPv4 = true
		case "::/0":
			noIPv6 = true
		}
	}
	if !noIPv4 || !noIPv6 || !ca.IsCA || ca.CheckSignatureFrom(ca) != nil || !ca.PermittedDNSDomainsCritical ||
		len(ca.PermittedDNSDomains) != 1 || ca.PermittedDNSDomains[0] != pilotHost || ca.KeyUsage&x509.KeyUsageCRLSign == 0 {
		return nil, errors.New("invalid staging root")
	}
	list, err := x509.ParseRevocationList(der)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(list.Raw, der) || list.CheckSignatureFrom(ca) != nil || !bytes.Equal(list.RawIssuer, ca.RawSubject) ||
		list.Number == nil || list.Number.Sign() <= 0 || list.ThisUpdate.After(now) ||
		now.Sub(list.ThisUpdate) >= 20*time.Minute || !now.Before(list.NextUpdate) {
		return nil, errors.New("invalid or stale staging list")
	}
	for _, ext := range list.Extensions {
		if ext.Critical {
			return nil, errors.New("expected a full staging list")
		}
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	return &tls.Config{RootCAs: roots, ServerName: pilotHost, MinVersion: tls.VersionTLS12,
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) != 2 || !state.VerifiedChains[0][1].Equal(ca) ||
				!time.Now().Before(list.NextUpdate) {
				return errors.New("invalid staging chain or expired list")
			}
			leaf := state.VerifiedChains[0][0]
			if leaf.IsCA || len(leaf.DNSNames) != 1 || leaf.DNSNames[0] != pilotHost || len(leaf.CRLDistributionPoints) != 1 || leaf.CRLDistributionPoints[0] != pilotList {
				return errors.New("unexpected staging certificate")
			}
			for _, entry := range list.RevokedCertificateEntries {
				if entry.SerialNumber.Cmp(leaf.SerialNumber) == 0 {
					return errors.New("withdrawn staging certificate")
				}
			}
			return nil
		}}, nil
}

type pilotTransport struct {
	transport http.RoundTripper
	key       string
}

// Keep the key out of the legacy agent URL and any request diagnostics.
func (p pilotTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != "POST" || req.URL.String() != "https://"+pilotHost+"/api/v1/agent?api_key=" {
		return nil, errors.New("unexpected staging destination")
	}
	out := req.Clone(req.Context())
	out.URL.RawQuery = ""
	out.Header.Set("x-sysward-api-key", p.key)
	return p.transport.RoundTrip(out)
}

func pilotReport(tr *http.Transport, key string, report AgentData) error {
	client := http.Client{Transport: pilotTransport{tr, key}, Timeout: 30 * time.Second, CheckRedirect: noPilotRedirect}
	return (SyswardApi{httpClient: client}).CheckIn(report)
}
