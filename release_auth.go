package main

import (
	"context"
	_ "embed"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/sysward/sysward-agent/internal/releaseauth"
)

// A signed channel ships its pins inside the previous trusted binary. No
// runtime setting or response can disable verification in that binary.
//
//go:embed release_keys.txt
var releaseKeys string

func verifyRelease(ctx context.Context, client *http.Client, location string, version int64, file *os.File) error {
	if releaseKeys == "unenrolled\n" {
		return nil
	}
	pairs, err := releaseauth.Parse(releaseKeys)
	if err != nil {
		return err
	}
	base, err := agentReleaseBase(config.Config().ReleaseURL)
	if err != nil {
		return err
	}
	object, ok := strings.CutPrefix(location, base.String()+"/")
	if !ok {
		return errors.New("unexpected update origin")
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	message, err := releaseauth.Message(object, version, file)
	if err != nil {
		return err
	}
	sig, err := releaseDownload(ctx, client, location+".sig")
	if err != nil {
		return errors.New("the release signature is unavailable")
	}
	defer sig.Close()
	data, err := io.ReadAll(io.LimitReader(sig, releaseauth.SignatureSize+1))
	if err != nil {
		return errors.New("cannot read the release signature")
	}
	return releaseauth.Verify(pairs, message, data)
}
