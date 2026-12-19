//go:build go1.26

package main

import "crypto/tls"

func observedTLS(state *tls.ConnectionState) string {
	if state == nil {
		return "http"
	}
	if len(state.VerifiedChains) == 0 {
		return "unverified"
	}
	switch state.CurveID {
	case tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024:
		return "hybrid"
	case tls.X25519, tls.CurveP256, tls.CurveP384, tls.CurveP521:
		return "classical"
	}
	return ""
}
