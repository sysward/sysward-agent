//go:build !go1.26

package main

import "crypto/tls"

// Older toolchains cannot reliably identify the selected group.
func observedTLS(state *tls.ConnectionState) string {
	if state == nil {
		return "http"
	}
	if len(state.VerifiedChains) == 0 {
		return "unverified"
	}
	return ""
}
