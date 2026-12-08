// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	godbus "github.com/godbus/dbus/v5"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

// OpenUserBus runs the bridge in an SSH exec session so the login user's process,
// not sshd's forwarding process, opens the D-Bus socket.
func (c *Client) OpenUserBus(ctx context.Context, path string) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	session, err := c.ssh.NewSession()
	if err != nil {
		return nil, fmt.Errorf("open SSH session for systemd-stdio-bridge: %w", err)
	}

	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()

		return nil, err
	}

	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()

		return nil, err
	}

	command := host.Command{Name: "systemd-stdio-bridge", Args: []string{"--user"}}
	if path != "" {
		command.Env = []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=" + godbus.EscapeBusAddressValue(path)}
	}

	var stderr host.Stderr

	session.Stderr = &stderr

	if err := session.Start(shell(command)); err != nil {
		_ = session.Close()

		return nil, fmt.Errorf("start systemd-stdio-bridge: %w", err)
	}

	return &userBus{
		Writer: stdin,
		Closer: session,
		output: stdout,
		exit: sync.OnceValue(func() error {
			if err := session.Wait(); err != nil {
				return stderr.Wrap(fmt.Errorf("systemd-stdio-bridge: %w", err))
			}

			return io.EOF
		}),
	}, nil
}

type userBus struct {
	io.Writer
	io.Closer
	output io.Reader
	exit   func() error
}

func (b *userBus) Read(p []byte) (int, error) {
	n, err := b.output.Read(p)
	if errors.Is(err, io.EOF) {
		return n, b.exit()
	}

	return n, err
}
