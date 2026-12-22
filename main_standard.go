//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"net/http"
	"runtime"
)

func main() { runStandardAgent() }

func GetHttpClient() http.Client {
	return newHTTPClient(&tls.Config{InsecureSkipVerify: runtime.GOOS != "darwin"})
}

const hostedPilot = false
