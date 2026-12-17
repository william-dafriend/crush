package metrics

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestListenerServesMetrics(t *testing.T) {
	t.Parallel()

	ln := New("127.0.0.1:0")
	require.NoError(t, ln.Start(t.Context()))
	defer func() {
		require.NoError(t, ln.Shutdown(t.Context()))
	}()

	resp, err := http.Get("http://" + ln.Addr() + MetricsPath)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, resp.Header.Get("Content-Type"), "text/plain")

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "crush_build_info")
}

func TestListenerRejectsOtherPaths(t *testing.T) {
	t.Parallel()

	ln := New("127.0.0.1:0")
	require.NoError(t, ln.Start(t.Context()))
	defer func() {
		require.NoError(t, ln.Shutdown(t.Context()))
	}()

	resp, err := http.Get("http://" + ln.Addr() + "/")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestListenerStopsWhenContextIsDone(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ln := New("127.0.0.1:0")
	require.NoError(t, ln.Start(ctx))
	addr := ln.Addr()

	cancel()

	// The shutdown runs in the listener's own goroutine; wait until the
	// port stops accepting connections.
	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + addr + MetricsPath)
		if err != nil {
			return true
		}
		_ = resp.Body.Close()
		return false
	}, 5*time.Second, 50*time.Millisecond)
}

func TestListenerBindFailureIsReturned(t *testing.T) {
	t.Parallel()

	ln := New("127.0.0.1:0")
	require.NoError(t, ln.Start(t.Context()))
	defer func() {
		require.NoError(t, ln.Shutdown(t.Context()))
	}()

	// The address is taken; a second listener on it must fail.
	other := New(ln.Addr())
	err := other.Start(context.Background())
	require.Error(t, err)
}
