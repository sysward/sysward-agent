package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMacOSAgentSelfUpdate(t *testing.T) {
	artifact := []byte("replacement agent")
	digest := sha256.Sum256(artifact)
	manifest := fmt.Sprintf("20 %x\n", digest)
	var requests int32
	var corrupt int32
	release := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/macos-arm64.release":
			fmt.Fprint(w, manifest)
		case "/macos-arm64/20/sysward":
			atomic.AddInt32(&requests, 1)
			if atomic.LoadInt32(&corrupt) != 0 {
				w.Write([]byte("corrupt transfer"))
			} else {
				w.Write(artifact)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer release.Close()
	base, err := agentReleaseBase(release.URL)
	require.NoError(t, err)
	target := filepath.Join(t.TempDir(), "sysward")
	require.NoError(t, os.WriteFile(target, []byte("currently installed"), 0755))

	verify := func(_ context.Context, path string, version int64) error {
		require.Equal(t, int64(20), version)
		proposed, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, artifact, proposed)
		return nil
	}
	run := func(current int64, verify func(context.Context, string, int64) error) (bool, error) {
		return updateMacOSAgent(context.Background(), release.Client(), base, target, current, verify)
	}

	rejected, err := run(19, func(context.Context, string, int64) error { return errors.New("invalid code signature") })
	require.Error(t, err)
	require.False(t, rejected)
	installed, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "currently installed", string(installed))

	atomic.StoreInt32(&corrupt, 1)
	rejected, err = run(19, verify)
	require.Error(t, err)
	require.False(t, rejected)
	installed, err = os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "currently installed", string(installed))

	atomic.StoreInt32(&corrupt, 0)
	updated, err := run(19, verify)
	require.NoError(t, err)
	require.True(t, updated)
	installed, err = os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, artifact, installed)

	updated, err = run(21, verify)
	require.NoError(t, err)
	require.False(t, updated)
	require.Equal(t, int32(3), atomic.LoadInt32(&requests))
}
