// mkrepo lays out an apt repository and a yum repository as static files, from
// a directory of .deb and .rpm packages. The output can be served by any web
// server or object store: nothing runs on the server.
//
//	mkrepo -in dist/packages -out dist/repo [-key-file private-key.asc] [-valid-days 14]
//
// With a key the repository metadata is signed (apt: InRelease and
// Release.gpg; yum: repomd.xml.asc) and the public key is written beside the
// repositories. Without one the repositories are unsigned, which is only good
// for testing. The passphrase of the key, if it has one, is read from the
// PACKAGE_SIGNING_PASSPHRASE environment variable.
//
// The apt Release file carries a Valid-Until date, -valid-days after it was
// made. Apt refuses the repository after that, so it must be regenerated and
// published more often than that.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"
)

func main() {
	in := flag.String("in", "", "directory that holds the .deb and .rpm packages")
	out := flag.String("out", "", "directory to write the repositories to (apt/ and yum/ inside it are replaced)")
	keyFile := flag.String("key-file", "", "armored OpenPGP private key to sign the metadata with; unsigned without")
	validDays := flag.Int("valid-days", 14, "days the apt Release file stays valid (Valid-Until); regenerate the repository more often than this")
	flag.Parse()
	if *in == "" || *out == "" || flag.NArg() != 0 || *validDays < 1 || *validDays > 3650 {
		flag.Usage()
		os.Exit(2)
	}
	now := time.Now().UTC()
	// SOURCE_DATE_EPOCH makes two runs over the same packages give the same files.
	if s := os.Getenv("SOURCE_DATE_EPOCH"); s != "" {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			fail(fmt.Errorf("SOURCE_DATE_EPOCH is not a number"))
		}
		now = time.Unix(n, 0).UTC()
	}
	var signer *signer
	if *keyFile != "" {
		var err error
		if signer, err = loadSigner(*keyFile, os.Getenv("PACKAGE_SIGNING_PASSPHRASE")); err != nil {
			fail(err)
		}
	}
	res, err := build(*in, *out, signer, now, time.Duration(*validDays)*24*time.Hour)
	if err != nil {
		fail(err)
	}
	state := "unsigned"
	if signer != nil {
		state = "signed by " + signer.fingerprint()
	}
	fmt.Printf("apt: %d packages, yum: %d packages, %s\n", res.debs, res.rpms, state)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "mkrepo:", err)
	os.Exit(1)
}
