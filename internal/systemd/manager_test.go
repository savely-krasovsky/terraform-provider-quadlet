// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package systemd

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/local"
)

// The local user bus is only read.
func TestManagerOverAUserBus(t *testing.T) {
	uid := os.Getuid()

	bus := fmt.Sprintf("/run/user/%d/bus", uid)
	if _, err := os.Stat(bus); err != nil {
		t.Skip("no user bus to talk to")
	}

	client, err := local.Connect(t.Context())
	require.NoError(t, err)

	defer client.Close()

	manager, err := Connect(t.Context(), uid, "", false, client.OpenBus)
	require.NoError(t, err)

	defer manager.Close()

	loaded, err := manager.Loaded(t.Context(), []string{"basic.target", "provider-test-missing.service"})
	require.NoError(t, err)
	require.Equal(t, []string{"basic.target"}, loaded)
	require.NoError(t, manager.Stop(t.Context(), nil))

	// Authentication alone must not let a custom path select another manager.
	_, err = Connect(t.Context(), uid, bus, true, client.OpenBus)
	require.ErrorContains(t, err, "does not match the configured scope")
}

func TestBusAuthenticationHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	_, err := Connect(ctx, 1000, "/custom/bus", false, func(_ context.Context, address string, _ bool) (io.ReadWriteCloser, error) {
		require.Equal(t, "/custom/bus", address)

		client, server := net.Pipe()

		t.Cleanup(func() { _ = server.Close() })

		return client, nil
	})
	require.Error(t, err)
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
}
