//go:build go1.27

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/sysward/sysward-agent/internal/releaseauth"
)

func TestOfflineSignatures(t *testing.T) {
	makeMessage := func(name, body string, version int64) []byte {
		t.Helper()
		m, err := releaseauth.Message(name, version, bytes.NewBufferString(body))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	message := makeMessage("sysward_x86_64", "test", 55)
	issue := func() (string, []byte) {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		ml, err := mldsa.GenerateKey(mldsa.MLDSA65())
		if err != nil {
			t.Fatal(err)
		}
		pin, sig, err := sign(message, key, ml)
		if err != nil {
			t.Fatal(err)
		}
		if err = mldsa.Verify(ml.PublicKey(), message, sig[ed25519.SignatureSize:], nil); err != nil {
			t.Fatal(err)
		}
		return pin, sig
	}
	a, sa := issue()
	b, sb := issue()
	check := func(pins string, msg, sig []byte, ok bool) {
		t.Helper()
		pairs, err := releaseauth.Parse(pins)
		if err != nil {
			t.Fatal(err)
		}
		if (releaseauth.Verify(pairs, msg, sig) == nil) != ok {
			t.Fatal("unexpected release acceptance")
		}
	}
	path := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(path+".pins", []byte(a), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".sig", sa, 0600); err != nil {
		t.Fatal(err)
	}
	if err := verify(path+".pins", path, message, 0); err != nil {
		t.Fatal(err)
	}
	if err := verify(path+".pins", path, makeMessage("sysward_x86_64", "other", 55), 0); err == nil {
		t.Fatal("accepted changed release")
	}
	if err := os.WriteFile(path+".pins", []byte(a+"\n"+b+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, selected := range []int{-1, 0, 1, 2, 3} {
		err := verify(path+".pins", path, message, selected)
		if (err == nil) != (selected == 0 || selected == 1) {
			t.Fatalf("unexpected result for pair %d", selected)
		}
	}
	check(a, message, sa, true)
	check(b, message, sa, false)
	both := a + "\n" + b
	check(both, message, sa, true)
	check(both, message, sb, true)
	mixed := append(bytes.Clone(sa[:64]), sb[64:]...)
	check(both, message, mixed, false)
	check(a, message, sa[64:], false)
	check(a, message, sa[:64], false)
	check(a, makeMessage("sysward_arm64", "test", 55), sa, false)
	check(a, makeMessage("sysward_x86_64", "test", 56), sa, false)
	check(a, makeMessage("sysward_x86_64", "edit", 55), sa, false)
}
