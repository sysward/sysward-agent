//go:build go1.27

// Command sign-release runs on the offline signer. It never writes private
// keys, accepts no key material on the command line and refuses overwrites.
package main

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/sysward/sysward-agent/internal/releaseauth"
)

func seed(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open a signing seed")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() != 32 {
		return nil, errors.New("supply a private 32-byte seed file with owner-only permissions")
	}
	data, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(data) != 32 {
		return nil, errors.New("cannot read a signing seed")
	}
	return data, nil
}

func sign(message []byte, ed ed25519.PrivateKey, ml *mldsa.PrivateKey) (string, []byte, error) {
	classic := ed25519.Sign(ed, message)
	pq, err := ml.Sign(rand.Reader, message, crypto.Hash(0))
	if err != nil {
		return "", nil, err
	}
	sig := append(classic, pq...)
	pin := base64.StdEncoding.EncodeToString(ed.Public().(ed25519.PublicKey)) + ":" + base64.StdEncoding.EncodeToString(ml.PublicKey().Bytes())
	pairs, err := releaseauth.Parse(pin)
	if err != nil {
		return "", nil, err
	}
	if err = releaseauth.Verify(pairs, message, sig); err != nil {
		return "", nil, err
	}
	return pin, sig, nil
}

func verify(pinPath, path string, message []byte, selected int) error {
	data, err := os.ReadFile(pinPath)
	if err != nil {
		return err
	}
	pairs, err := releaseauth.Parse(string(data))
	if err != nil {
		return err
	}
	if selected < 0 || selected > len(pairs) {
		return errors.New("unknown signing pair")
	}
	if selected > 0 {
		pairs = pairs[selected-1 : selected]
	}
	f, err := os.Open(path + ".sig")
	if err != nil {
		return err
	}
	defer f.Close()
	signature, err := io.ReadAll(io.LimitReader(f, releaseauth.SignatureSize+1))
	if err != nil {
		return err
	}
	return releaseauth.Verify(pairs, message, signature)
}

func run() error {
	selected := flag.Int("verify-pair", 0, "require the numbered public pair (starting at 1)")
	verifyOnly := flag.String("verify", "", "use only a trusted public key file and the adjacent signature")
	edPath := flag.String("ed25519-seed", "", "private Ed25519 seed file")
	mlPath := flag.String("mldsa65-seed", "", "private ML-DSA-65 seed file")
	version := flag.Int64("version", 0, "release number")
	object := flag.String("object", "", "published object path relative to the release root")
	flag.Parse()
	if flag.NArg() != 1 {
		return errors.New("supply one release file")
	}
	input, err := os.Open(flag.Arg(0))
	if err != nil {
		return err
	}
	defer input.Close()
	message, err := releaseauth.Message(*object, *version, input)
	if err != nil {
		return err
	}
	if *verifyOnly != "" {
		if *edPath != "" || *mlPath != "" {
			return errors.New("do not supply signing keys in verification mode")
		}
		if err := verify(*verifyOnly, flag.Arg(0), message, *selected); err != nil {
			return err
		}
		fmt.Println("Verified release signature.")
		return nil
	}
	if *selected != 0 {
		return errors.New("select a pair only in verification mode")
	}
	ed, err := seed(*edPath)
	if err != nil {
		return err
	}
	ml, err := seed(*mlPath)
	if err != nil {
		return err
	}
	if bytes.Equal(ed, ml) {
		return errors.New("use independent signing seeds")
	}
	key, err := mldsa.NewPrivateKey(mldsa.MLDSA65(), ml)
	if err != nil {
		return err
	}
	pin, sig, err := sign(message, ed25519.NewKeyFromSeed(ed), key)
	if err != nil {
		return err
	}
	path := flag.Arg(0) + ".sig"
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	_, err = out.Write(sig)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		os.Remove(path)
		return errors.New("cannot save the signature")
	}
	fmt.Println(pin)
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
