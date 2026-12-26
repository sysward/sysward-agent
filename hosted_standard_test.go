//go:build !hostedpilot

package main

import (
	"crypto/tls"
	"net/http"
	"runtime"
	"testing"
)

func TestHostedStandardPolicy(t *testing.T) {
	saved, savedAPI := config, api
	t.Cleanup(func() { config, api = saved, savedAPI })
	for _, tc := range []struct {
		host   string
		hosted bool
	}{
		{"sysward.com", true}, {"SysWard.COM", true}, {"sysward.com:443", true}, {"sysward.com.", true},
		{"sysward.com:8443", false}, {"sysward.com.invalid", false}, {"local.sysward.com", false},
		{"my-appliance", false}, {"127.0.0.1", false}, {"[::1]:8443", false},
	} {
		t.Run(tc.host, func(t *testing.T) {
			a := &Agent{}
			a.applyConfig(ConfigSettings{Host: tc.host, Protocol: "http"})
			want := "http"
			if tc.hosted {
				want = "https"
			}
			if config.Config().Protocol != want {
				t.Fatalf("want protocol %s", want)
			}
			for _, client := range []http.Client{a.api.(SyswardApi).httpClient, api.(SyswardApi).httpClient, GetHttpClient()} {
				policy := client.Transport.(*http.Transport).TLSClientConfig
				if tc.hosted {
					if policy.InsecureSkipVerify || policy.MinVersion < tls.VersionTLS12 || client.CheckRedirect == nil || client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
						t.Fatal("unsafe hosted request policy")
					}
				} else if policy.InsecureSkipVerify != (runtime.GOOS != "darwin") || client.CheckRedirect != nil {
					t.Fatal("appliance behavior changed")
				}
			}
		})
	}
}
