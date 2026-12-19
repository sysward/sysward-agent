package main

import "testing"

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
	if got != (CryptoInventory{"supported", "absent", "supported", "supported", "classical"}) {
		t.Fatalf("%+v", got)
	}
	if got := cryptoInventory(func(string, ...string) string { return "" }, ""); got != (CryptoInventory{}) {
		t.Fatalf("missing tools: %+v", got)
	}
	if !hosted("SYSWARD.com:443") || hosted("sysward.com.example") || !hosted("staging.sysward.com.") {
		t.Fatal("host matching")
	}
}
