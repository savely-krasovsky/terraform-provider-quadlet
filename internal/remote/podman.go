// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package remote

import (
	"context"
	"io"
	"net"
	"net/url"
	"os"
	"time"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

// Let Podman open the system socket so the root SSH key needs no forwarding.
func (c *Client) dialPodman(ctx context.Context, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	socket := url.URL{Scheme: "unix", Path: address}

	stream, err := c.openStream(host.Command{
		Name: "podman", Args: []string{"--url=" + socket.String(), "system", "dial-stdio"},
		CaptureStderr: true,
	})
	if err != nil {
		return nil, err
	}

	return &podmanConn{ReadWriteCloser: stream, addr: net.UnixAddr{Name: address, Net: "unix"}}, nil
}

// SSH streams have no per-channel deadlines. The operation context closes
// the SSH transport, including any dial still in progress.
type podmanConn struct {
	io.ReadWriteCloser
	addr net.UnixAddr
}

func (c *podmanConn) LocalAddr() net.Addr            { return &net.UnixAddr{Net: "unix"} }
func (c *podmanConn) RemoteAddr() net.Addr           { return &c.addr }
func (*podmanConn) SetDeadline(time.Time) error      { return os.ErrNoDeadline }
func (*podmanConn) SetReadDeadline(time.Time) error  { return os.ErrNoDeadline }
func (*podmanConn) SetWriteDeadline(time.Time) error { return os.ErrNoDeadline }
