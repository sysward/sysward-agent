//go:build !hostedpilot

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/sysward/sysward-agent/internal/releaseauth"
)

func TestSignedReleaseBeforeExecution(t *testing.T) {
	oldKeys, oldConfig := releaseKeys, config
	t.Cleanup(func() { releaseKeys, config = oldKeys, oldConfig })
	ed, sk, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ml, key, err := mldsa65.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pins := base64.StdEncoding.EncodeToString(ed) + ":" + base64.StdEncoding.EncodeToString(ml.Bytes()) + "\n"
	for _, object := range []string{"sysward_x86_64", "macos-arm64/55/sysward", "hosted/digest/sysward"} {
		for _, scenario := range []string{"valid", "missing", "extra", "ed-invalid", "pq-invalid", "wrong-version", "invalid-pin", "modified"} {
			t.Run(object+"/"+scenario, func(t *testing.T) {
				dir := t.TempDir()
				dest := filepath.Join(dir, "sysward")
				marker := filepath.Join(dir, "executed")
				if err := os.WriteFile(dest, []byte("previous"), 0700); err != nil {
					t.Fatal(err)
				}
				payload := []byte(fmt.Sprintf("#!/bin/sh\ntouch '%s'\necho SysWard Agent v55\n", marker))
				version := int64(55)
				releaseKeys = pins
				if scenario == "invalid-pin" {
					releaseKeys = "invalid"
				}
				if scenario == "wrong-version" {
					version = 54
				}
				message, err := releaseauth.Message(object, version, bytes.NewReader(payload))
				if err != nil {
					t.Fatal(err)
				}
				sig := make([]byte, releaseauth.SignatureSize)
				copy(sig, ed25519.Sign(sk, message))
				if err = mldsa65.SignTo(key, message, nil, true, sig[64:]); err != nil {
					t.Fatal(err)
				}
				switch scenario {
				case "extra":
					sig = append(sig, 0)
				case "ed-invalid":
					sig[0] ^= 1
				case "pq-invalid":
					sig[64] ^= 1
				case "modified":
					payload = append(payload, '\n')
				}
				server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/" + object:
						w.Write(payload)
					case "/" + object + ".sig":
						if scenario == "missing" {
							http.NotFound(w, r)
							return
						}
						w.Write(sig)
					default:
						t.Error("unexpected release request")
						http.NotFound(w, r)
					}
				}))
				defer server.Close()
				config = SyswardConfig{AgentConfig: ConfigSettings{ReleaseURL: server.URL}}
				location := server.URL + "/" + object
				if object == "sysward_x86_64" {
					err = downloadAgentUpdate(server.Client(), location, dest, 55)
				} else {
					digest := sha256.Sum256(payload)
					_, err = installPinnedBuild(context.Background(), server.Client(), location, dest, 55, digest[:], verifyAgentVersion)
				}
				_, executed := os.Stat(marker)
				result, e := os.ReadFile(dest)
				if e != nil {
					t.Fatal(e)
				}
				if scenario == "valid" {
					if err != nil || executed != nil || !bytes.Equal(result, payload) {
						t.Fatalf("valid update did not run: %v", err)
					}
				} else if err == nil || !os.IsNotExist(executed) || string(result) != "previous" {
					t.Fatal("untrusted build ran or replaced the original")
				}
			})
		}
	}
}
