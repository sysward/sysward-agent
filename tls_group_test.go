//go:build go1.26

package main

import (
	"crypto/tls"
	"crypto/x509"
	"testing"
)

// The loopback update test enables the hybrid group on modern Go.
const verifiedUpdateGroup = "hybrid"

func TestObservedGroup(t *testing.T) {
	for group, want := range map[tls.CurveID]string{tls.X25519MLKEM768: "hybrid", tls.SecP256r1MLKEM768: "hybrid", tls.SecP384r1MLKEM1024: "hybrid", tls.X25519: "classical", tls.CurveP256: "classical", 0: ""} {
		state := tls.ConnectionState{CurveID: group, VerifiedChains: [][]*x509.Certificate{{}}}
		if got := observedTLS(&state); got != want {
			t.Errorf("group %v: got %q, want %q", group, got, want)
		}
		state.VerifiedChains = nil
		if got := observedTLS(&state); got != "unverified" {
			t.Errorf("unverified group %v: %q", group, got)
		}
	}
}
