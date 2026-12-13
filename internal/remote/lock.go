// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package remote

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

// Lock dedicates this connection to one operation under a remote kernel flock.
// Releasing or losing either lease closes SSH/SFTP and cancels the operation.
func (c *Client) Lock(ctx context.Context, filename string, exclusive bool) (context.Context, func(), error) {
	if err := c.CheckPath(filename); err != nil {
		return nil, nil, err
	}

	lease, cancel := context.WithCancel(ctx)
	closeConnection := sync.OnceFunc(func() {
		_ = c.ssh.Close()

		cancel()
	})
	stop := context.AfterFunc(ctx, closeConnection)
	release := func() {
		stop()
		closeConnection()
	}

	flag := "--shared"
	if exclusive {
		flag = "--exclusive"
	}

	// Keep stdin open so the remote cat holds the lock until connection teardown.
	stream, err := c.openStream(host.Command{
		Name:          "flock",
		CaptureStderr: true,
		Args:          []string{flag, "--no-fork", filename, "sh", "-c", "printf 'locked\\n'; cat >/dev/null"},
	})
	if err != nil {
		release()

		return nil, nil, err
	}

	line, err := bufio.NewReader(stream).ReadString('\n')
	if err != nil {
		release()

		return nil, nil, fmt.Errorf("acquire remote deployment lock: %w", err)
	}

	if line != "locked\n" {
		release()

		return nil, nil, fmt.Errorf("unexpected deployment lock response: %q", line)
	}

	go func() {
		_, _ = io.Copy(io.Discard, stream)

		release()
	}()

	return lease, release, nil
}
