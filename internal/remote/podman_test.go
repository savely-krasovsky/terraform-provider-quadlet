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

func TestSystemPodmanDialsRequestedUnixSocketOverSSH(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		socket  string
		command string
	}{
		{"/run/podman/podman.sock", "podman --url=unix:///run/podman/podman.sock system dial-stdio"},
		{"/custom/api #2.sock", "podman --url=unix:///custom/api%20%232.sock system dial-stdio"},
	} {
		t.Run(tc.command, func(t *testing.T) {
			t.Parallel()

			payload := []byte("POST /secrets/create\r\n\r\n\x00test")
			commands := make(chan string, 1)
			config := startTestServerWithHandler(t, false, func(session sshserver.Session) {
				commands <- session.RawCommand()

				_, _ = io.CopyN(session, session, int64(len(payload)))
			})
			config.System = true

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			client, err := Connect(ctx, config)
			require.NoError(t, err)

			defer client.Close()

			conn, err := client.DialContext(ctx, "unix", tc.socket)
			require.NoError(t, err)

			defer conn.Close()

			_, err = conn.Write(payload)
			require.NoError(t, err)

			reply, err := io.ReadAll(conn)
			require.NoError(t, err)
			require.Equal(t, payload, reply)
			require.Equal(t, tc.command, <-commands)
		})
	}
}
