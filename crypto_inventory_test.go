package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCryptoInventory(t *testing.T) {
	q := func(name string, args ...string) string {
		switch name {
		case "ssh":
			if args[1] == "kex" {
				return "curve25519-sha256\nmlkem768x25519-sha256\n"
			}
			return "ssh-ed25519"
		case "sshd":
			return "port 22\nkexalgorithms curve25519-sha256,sntrup761x25519-sha512@openssh.com\n"
		case "openssl":
			return "P-256:X25519MLKEM768"
		}
		return ""
	}
	got := cryptoInventory(q, "classical")
	if got != (CryptoInventory{SSHKEX: "supported", SSHKey: "absent", SSHServer: "supported", OpenSSL: "supported", AgentTLS: "classical"}) {
		t.Fatalf("%+v", got)
	}
	if got := cryptoInventory(func(string, ...string) string { return "" }, ""); got != (CryptoInventory{}) {
		t.Fatalf("missing tools: %+v", got)
	}
}

func TestCryptoJobsObservation(t *testing.T) {
	oldConfig, oldReader := config, fileReader
	defer func() { config, fileReader = oldConfig, oldReader }()
	r := new(MockReader)
	r.On("FileExists", "/opt/sysward/bin/uid").Return(true)
	r.On("ReadFile", "/opt/sysward/bin/uid").Return([]byte("test"), nil)
	fileReader = r
	for _, tc := range []struct {
		secure bool
		status int
		want   string
	}{{false, 200, "http"}, {true, 200, "unverified"}, {false, 503, ""}} {
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(tc.status)
			w.Write([]byte("[]"))
		})
		s := httptest.NewUnstartedServer(handler)
		protocol := "http"
		if tc.secure {
			s.StartTLS()
			protocol = "https"
		} else {
			s.Start()
		}
		config = SyswardConfig{AgentConfig: ConfigSettings{Host: s.Listener.Addr().String(), Protocol: protocol}}
		var observation jobObservation
		client := *s.Client()
		if tc.secure {
			client.Transport.(*http.Transport).TLSClientConfig.InsecureSkipVerify = true
		}
		a := SyswardApi{httpClient: client, observation: &observation}
		jobs := a.GetJobs()
		wantJobs := ""
		if tc.status == 200 {
			wantJobs = "[]"
		}
		if plain := (SyswardApi{httpClient: client}).GetJobs(); plain != wantJobs {
			t.Fatalf("optional observer changed job response: %q", plain)
		}
		s.Close()
		if got := observation.transport; jobs != wantJobs || got != tc.want {
			t.Fatalf("jobs %q, observed %q, want %q", jobs, got, tc.want)
		}
	}
}

func TestCryptoOnWire(t *testing.T) {
	report := cryptoInventory(func(string, ...string) string { return "private-placeholder" }, "http")
	data, err := (AgentData{Crypto: &report}).ToJson()
	var decoded struct {
		Inventory CryptoInventory `json:"crypto_inventory"`
	}
	if err != nil || strings.Contains(data, "private-placeholder") || json.Unmarshal([]byte(data), &decoded) != nil || decoded.Inventory != report || decoded.Inventory.AgentTLS != "http" {
		t.Fatal("unexpected inventory encoding")
	}
}
