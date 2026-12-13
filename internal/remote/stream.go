// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package remote

import (
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

// openStream runs a binary protocol over SSH stdio. Closing the client
// interrupts a blocked stream, including startup and protocol negotiation.
func (c *Client) openStream(command host.Command) (io.ReadWriteCloser, error) {
	session, err := c.ssh.NewSession()
	if err != nil {
		return nil, fmt.Errorf("open SSH session for %s: %w", command.Name, err)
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

	var stderr host.Stderr

	session.Stderr = io.Discard
	if command.CaptureStderr {
		session.Stderr = &stderr
	}

	if err := session.Start(shell(command)); err != nil {
		_ = session.Close()

		return nil, fmt.Errorf("start %s: %w", command.Name, err)
	}

	return &commandStream{
		Writer: stdin,
		Closer: session,
		output: stdout,
		exit: sync.OnceValue(func() error {
			if err := session.Wait(); err != nil {
				return stderr.Wrap(fmt.Errorf("%s: %w", command.Name, err))
			}

			return io.EOF
		}),
	}, nil
}

type commandStream struct {
	io.Writer
	io.Closer
	output io.Reader
	exit   func() error
}

func (b *commandStream) Read(p []byte) (int, error) {
	n, err := b.output.Read(p)
	if errors.Is(err, io.EOF) {
		return n, b.exit()
	}

	return n, err
}

// Preserve the exit diagnostic if the bridge fails before the first write.
func (b *commandStream) Write(p []byte) (int, error) {
	n, err := b.Writer.Write(p)
	if errors.Is(err, io.EOF) {
		return n, b.exit()
	}

	return n, err
}
