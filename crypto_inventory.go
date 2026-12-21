package main

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Only send the results of local capability queries, never keys or configuration.
type CryptoInventory struct {
	CertStatus string `json:"cert_status,omitempty"`
	SSHKEX     string `json:"ssh_kex,omitempty"`
	SSHKey     string `json:"ssh_key,omitempty"`
	SSHServer  string `json:"ssh_server,omitempty"`
	OpenSSL    string `json:"openssl,omitempty"`
	AgentTLS   string `json:"agent_tls,omitempty"`
}

func localCryptoQuery(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	// Cron can omit the system sbin directory. sshd also requires an absolute path.
	switch name {
	case "sshd":
		name = "/usr/sbin/sshd"
	case "ssh", "openssl":
		name = "/usr/bin/" + name
	default:
		return ""
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = 100 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
}

func capability(output string, names ...string) string {
	tokens := strings.FieldsFunc(strings.ToLower(output), func(r rune) bool { return strings.ContainsRune(" \t\n\r,:", r) })
	if len(tokens) == 0 {
		return ""
	}
	for _, token := range tokens {
		for _, name := range names {
			if token == name {
				return "supported"
			}
		}
	}
	return "absent"
}

func cryptoInventory(query func(string, ...string) string, transport string) CryptoInventory {
	hybrid := []string{"mlkem768x25519-sha256", "sntrup761x25519-sha512", "sntrup761x25519-sha512@openssh.com"}
	report := CryptoInventory{
		SSHKEX:   capability(query("ssh", "-Q", "kex"), hybrid...),
		SSHKey:   capability(query("ssh", "-Q", "key"), "ssh-mldsa44-ed25519", "mldsa44-ed25519"),
		OpenSSL:  capability(query("openssl", "list", "-tls-groups"), "x25519mlkem768", "secp256r1mlkem768", "secp384r1mlkem1024"),
		AgentTLS: transport,
	}
	for _, line := range strings.Split(query("sshd", "-T"), "\n") {
		if strings.HasPrefix(line, "kexalgorithms ") {
			report.SSHServer = capability(strings.TrimPrefix(line, "kexalgorithms "), hybrid...)
			break
		}
	}
	return report
}
