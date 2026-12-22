package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"time"
)

// Bound optional observation work without rejecting a longer chain on the connection.
const maxObservedCertificates = 16

// Only the current successful job request can contribute a certificate result.
// The worker never touches the client, the request, the job or the next run.
type jobObservation struct {
	transport string
	result    <-chan string
}

func (j *jobObservation) observeCertificate(host string, state *tls.ConnectionState) {
	if host == "" || (state != nil && len(state.PeerCertificates) > maxObservedCertificates) {
		return
	}
	result := make(chan string, 1)
	j.result = result
	switch {
	case state == nil:
		result <- "http"
	case len(state.VerifiedChains) > 0:
		// Preserve the result of a client that already verifies its peer.
		result <- "trusted"
	case len(state.PeerCertificates) > 0:
		// Loading system roots can be slow. Never hold up a job or check-in.
		peers := state.PeerCertificates
		now := time.Now()
		go func() {
			result <- checkCertificate(host, peers, nil, now)
		}()
	}
}

func (j jobObservation) certificateStatus() string {
	select {
	case status := <-j.result:
		return status
	default:
		return ""
	}
}

// A nil root pool selects the system trust store. Never trust a certificate
// solely because the server supplied it. Keep names, certificates and errors local.
func checkCertificate(host string, peers []*x509.Certificate, roots *x509.CertPool, now time.Time) string {
	if host == "" || len(peers) == 0 {
		return ""
	}
	// Report leaf problems consistently even if the platform checks trust first.
	leaf := peers[0]
	switch {
	case now.Before(leaf.NotBefore):
		return "not_yet_valid"
	case now.After(leaf.NotAfter):
		return "expired"
	case leaf.VerifyHostname(host) != nil:
		return "hostname_mismatch"
	}
	intermediates := x509.NewCertPool()
	for _, cert := range peers[1:] {
		intermediates.AddCert(cert)
	}
	_, err := leaf.Verify(x509.VerifyOptions{
		DNSName: host, Roots: roots, Intermediates: intermediates, CurrentTime: now,
	})
	return certificateLabel(err, now)
}

func certificateLabel(err error, now time.Time) string {
	if err == nil {
		return "trusted"
	}
	var invalid x509.CertificateInvalidError
	var mismatch x509.HostnameError
	var unknown x509.UnknownAuthorityError
	var unavailable x509.SystemRootsError
	switch {
	case errors.As(err, &unavailable):
		return "no_roots"
	case errors.As(err, &mismatch):
		return "hostname_mismatch"
	case errors.As(err, &unknown):
		return "unknown_authority"
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired && invalid.Cert != nil:
		if now.Before(invalid.Cert.NotBefore) {
			return "not_yet_valid"
		}
		return "expired"
	default:
		return "invalid"
	}
}
