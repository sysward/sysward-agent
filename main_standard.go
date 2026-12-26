//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"net/http"
	"runtime"
)

func main() { runStandardAgent() }

func GetHttpClient() http.Client {
	if config != nil && (config.Config().VerifyTLS || config.Config().hosted()) {
		client := newHTTPClient(&tls.Config{MinVersion: tls.VersionTLS12})
		// A redirect can change the endpoint or downgrade the protocol.
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		return client
	}
	// Keep the smaller classical ClientHello for legacy appliances.
	return newHTTPClient(&tls.Config{
		InsecureSkipVerify: runtime.GOOS != "darwin",
		CurvePreferences:   []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384, tls.CurveP521},
	})
}

const hostedPilot = false
