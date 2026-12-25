//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"net/http"
	"runtime"
)

func main() { runStandardAgent() }

func GetHttpClient() http.Client {
	if config != nil && config.Config().VerifyTLS {
		client := newHTTPClient(&tls.Config{MinVersion: tls.VersionTLS12})
		// A redirect can change the endpoint or downgrade the protocol.
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		return client
	}
	return newHTTPClient(&tls.Config{InsecureSkipVerify: runtime.GOOS != "darwin"})
}

const hostedPilot = false
