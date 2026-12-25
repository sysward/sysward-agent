//go:build !hostedpilot && go1.22

package main

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// Only accept CONNECT to this test's loopback listener. The proxy never
// terminates TLS, inspects the payload, or dials a caller-supplied address.
func applianceProxy(t *testing.T, target string, reject bool) *atomic.Int32 {
	t.Helper()
	var connects atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.RequestURI != target || r.Header.Get("X-Sysward-Uid") != "" {
			t.Error("unexpected request outside the TLS tunnel")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		connects.Add(1)
		if reject {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		upstream, err := net.DialTimeout("tcp", target, 2*time.Second)
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer client.Close()
		deadline := time.Now().Add(10 * time.Second)
		client.SetDeadline(deadline)
		upstream.SetDeadline(deadline)
		io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n")
		done := make(chan struct{})
		go func() {
			io.Copy(upstream, buf)
			upstream.Close()
			close(done)
		}()
		io.Copy(client, upstream)
		client.Close()
		<-done
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	return &connects
}
