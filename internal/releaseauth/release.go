// Package releaseauth verifies detached signatures against independent,
// preinstalled keys. Neither the download nor its signature supplies keys.
package releaseauth

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

const SignatureSize = ed25519.SignatureSize + mldsa65.SignatureSize

// Message binds the exact relative object path (including the target),
// release number, byte count and SHA-256 digest. Mirrors preserve these paths.
func Message(object string, version int64, body io.Reader) ([]byte, error) {
	if version <= 0 || object == "" || len(object) > 256 || strings.HasPrefix(object, "/") || strings.HasSuffix(object, "/") || strings.Contains(object, "//") {
		return nil, errors.New("invalid release identity")
	}
	for _, c := range object {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '/') {
			return nil, errors.New("unexpected release path")
		}
	}
	hash := sha256.New()
	size, err := io.Copy(hash, body)
	if err != nil || size == 0 {
		return nil, errors.New("cannot read release payload")
	}
	return []byte(fmt.Sprintf("sysward-agent-v1\nobject=%s\nversion=%d\nsize=%d\nsha256=%x\n", object, version, size, hash.Sum(nil))), nil
}

type Pair struct {
	ed ed25519.PublicKey
	ml mldsa65.PublicKey
}

func Parse(data string) ([]Pair, error) {
	lines := strings.Split(strings.TrimSuffix(data, "\n"), "\n")
	if len(lines) > 2 {
		return nil, errors.New("expected one signing pair or an overlapping rotation")
	}
	var pairs []Pair
	for _, line := range lines {
		a, b, ok := strings.Cut(line, ":")
		ed, err := base64.StdEncoding.Strict().DecodeString(a)
		ml, err2 := base64.StdEncoding.Strict().DecodeString(b)
		p := Pair{ed: ed}
		if !ok || err != nil || err2 != nil || len(ed) != ed25519.PublicKeySize || p.ml.UnmarshalBinary(ml) != nil {
			return nil, errors.New("invalid release trust entry")
		}
		pairs = append(pairs, p)
	}
	return pairs, nil
}

func Verify(pairs []Pair, message, sig []byte) error {
	if len(sig) != SignatureSize || len(message) == 0 {
		return errors.New("incomplete release signature or message")
	}
	for _, pair := range pairs {
		if len(pair.ed) == ed25519.PublicKeySize && ed25519.Verify(pair.ed, message, sig[:ed25519.SignatureSize]) &&
			mldsa65.Verify(&pair.ml, message, nil, sig[ed25519.SignatureSize:]) {
			return nil
		}
	}
	return errors.New("the release lacks two valid signatures from one trusted pair")
}
