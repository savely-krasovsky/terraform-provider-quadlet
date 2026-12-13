// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package remote

import (
	"context"
	"io"
	"testing"
	"time"

	sshserver "github.com/gliderlabs/ssh"
	"github.com/stretchr/testify/require"
)

func TestOpenBusRunsBridgeOverSSHStdio(t *testing.T) {
	t.Parallel()

	cases := []struct {
		system        bool
		path, command string
	}{
		{false, "", "systemd-stdio-bridge --user"},
		{false, "/custom/bus,name", "env DBUS_SESSION_BUS_ADDRESS=unix:path=/custom/bus%2cname systemd-stdio-bridge --user"},
		{true, "", "systemd-stdio-bridge --system"},
		{true, "/custom/bus,name", "env DBUS_SYSTEM_BUS_ADDRESS=unix:path=/custom/bus%2cname systemd-stdio-bridge --system"},
	}
	for _, tc := range cases {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			commands := make(chan string, 1)
			config := startTestServerWithHandler(t, false, func(session sshserver.Session) {
				commands <- session.RawCommand()

				_, _ = io.WriteString(session.Stderr(), "diagnostic, not part of the D-Bus byte stream")
				_, _ = io.CopyN(session, session, 4)
			})

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			client, err := Connect(ctx, config)
			require.NoError(t, err)

			defer client.Close()

			stream, err := client.OpenBus(ctx, tc.path, tc.system)
			require.NoError(t, err)

			defer stream.Close()

			payload := []byte{0, 'A', '\r', '\n'}
			_, err = stream.Write(payload)
			require.NoError(t, err)

			reply, err := io.ReadAll(stream)
			require.NoError(t, err)
			require.Equal(t, payload, reply)
			require.Equal(t, tc.command, <-commands)
		})
	}
}

func TestUserBusReportsBridgeFailure(t *testing.T) {
	config := startTestServerWithHandler(t, false, func(session sshserver.Session) {
		_, _ = io.WriteString(session.Stderr(), "Failed to connect to bus")
		_ = session.Exit(1)
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	client, err := Connect(ctx, config)
	require.NoError(t, err)

	defer client.Close()

	stream, err := client.OpenBus(ctx, "", false)
	require.NoError(t, err)

	defer stream.Close()

	_, err = io.ReadAll(stream)
	require.ErrorContains(t, err, "systemd-stdio-bridge: ")
	require.ErrorContains(t, err, "Failed to connect to bus")
}
