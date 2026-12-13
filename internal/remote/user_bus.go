// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package remote

import (
	"context"
	"io"

	godbus "github.com/godbus/dbus/v5"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

// OpenBus runs the bridge as the login user, avoiding SSH socket forwarding.
func (c *Client) OpenBus(ctx context.Context, path string, system bool) (io.ReadWriteCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	scope, addressVar := "--user", "DBUS_SESSION_BUS_ADDRESS"
	if system {
		scope, addressVar = "--system", "DBUS_SYSTEM_BUS_ADDRESS"
	}

	command := host.Command{Name: "systemd-stdio-bridge", Args: []string{scope}, CaptureStderr: true}
	if path != "" {
		command.Env = []string{addressVar + "=unix:path=" + godbus.EscapeBusAddressValue(path)}
	}

	return c.openStream(command)
}
