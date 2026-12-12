package main

import (
	"bytes"
	"crypto"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

type signer struct{ entity *openpgp.Entity }

var signConfig = &packet.Config{DefaultHash: crypto.SHA256}

// loadSigner reads one armored private key. Errors never carry the key or the
// passphrase.
func loadSigner(path, passphrase string) (*signer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	keys, err := openpgp.ReadArmoredKeyRing(bytes.NewReader(raw))
	if err != nil || len(keys) == 0 {
		return nil, errors.New("signing key: not an armored OpenPGP key")
	}
	if len(keys) != 1 {
		return nil, errors.New("signing key: the file must hold exactly one key")
	}
	e := keys[0]
	if e.PrivateKey == nil {
		return nil, errors.New("signing key: this is a public key, the private key is needed")
	}
	if e.PrivateKey.Encrypted {
		if passphrase == "" {
			return nil, errors.New("signing key: the key has a passphrase, set PACKAGE_SIGNING_PASSPHRASE")
		}
		if err := e.DecryptPrivateKeys([]byte(passphrase)); err != nil {
			return nil, errors.New("signing key: the passphrase does not open the key")
		}
	}
	if _, ok := e.SigningKey(time.Now()); !ok {
		return nil, errors.New("signing key: the key cannot sign, or it has expired")
	}
	return &signer{entity: e}, nil
}

func (s *signer) fingerprint() string {
	return strings.ToUpper(fmt.Sprintf("%x", s.entity.PrimaryKey.Fingerprint))
}

func (s *signer) detachSign(data []byte) ([]byte, error) {
	var out bytes.Buffer
	if err := openpgp.ArmoredDetachSign(&out, s.entity, bytes.NewReader(data), signConfig); err != nil {
		return nil, fmt.Errorf("signing: %w", err)
	}
	return out.Bytes(), nil
}

func (s *signer) clearSign(data []byte) ([]byte, error) {
	key, ok := s.entity.SigningKey(time.Now())
	if !ok {
		return nil, errors.New("signing: the key cannot sign")
	}
	var out bytes.Buffer
	w, err := clearsign.Encode(&out, key.PrivateKey, signConfig)
	if err != nil {
		return nil, fmt.Errorf("signing: %w", err)
	}
	if _, err := w.Write(data); err != nil {
		return nil, fmt.Errorf("signing: %w", err)
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("signing: %w", err)
	}
	out.WriteByte('\n')
	return out.Bytes(), nil
}

// publicKey gives the public half, armored for people and yum, and binary for
// apt's signed-by.
func (s *signer) publicKey() (armored, binary []byte, err error) {
	var bin bytes.Buffer
	if err := s.entity.Serialize(&bin); err != nil {
		return nil, nil, err
	}
	var asc bytes.Buffer
	w, err := armor.Encode(&asc, openpgp.PublicKeyType, nil)
	if err != nil {
		return nil, nil, err
	}
	if _, err := w.Write(bin.Bytes()); err != nil {
		return nil, nil, err
	}
	if err := w.Close(); err != nil {
		return nil, nil, err
	}
	asc.WriteByte('\n')
	return asc.Bytes(), bin.Bytes(), nil
}
