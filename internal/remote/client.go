// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

// Package remote is the SSH side of a host: commands, SFTP and socket forwarding.
package remote

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"github.com/skeema/knownhosts"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

type Config struct {
	System                   bool
	Host                     string
	Port                     int
	User                     string
	PrivateKeyFile           string
	KnownHostsFile           string
	HostKey                  string
	InsecureSkipHostKeyCheck bool
}

type Client struct {
	ssh       *ssh.Client
	system    bool
	fs        *sftp.Client
	filesMu   sync.Mutex
	closeOnce sync.Once
}

func expandHome(name string) (string, error) {
	if name != "~" && !strings.HasPrefix(name, "~/") {
		return name, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}

	if name == "~" {
		return home, nil
	}

	return filepath.Join(home, strings.TrimPrefix(name, "~/")), nil
}

// Connect opens a connection that outlives ctx, which only bounds the handshake.
func Connect(ctx context.Context, config Config) (*Client, error) {
	return connect(ctx, config, os.Getenv("SSH_AUTH_SOCK"))
}

func connect(ctx context.Context, config Config, agentSocket string) (*Client, error) {
	address := net.JoinHostPort(config.Host, fmt.Sprint(config.Port))

	verify, algorithms, err := hostVerifier(config, address)
	if err != nil {
		return nil, err
	}

	auth, agentConn, err := authentication(ctx, config.PrivateKeyFile, agentSocket)
	if err != nil {
		return nil, err
	}

	// The agent is only used during authentication, not by established sessions.
	if agentConn != nil {
		defer agentConn.Close()
	}

	sshConfig := &ssh.ClientConfig{
		User:              config.User,
		Auth:              auth,
		HostKeyCallback:   verify,
		HostKeyAlgorithms: algorithms,
	}

	// A newly booted VM may not have started sshd yet. Authentication and host
	// verification failures are permanent; only connection failures are retried.
	var conn net.Conn
	for {
		conn, err = (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", address)
		if err == nil {
			break
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("connect to SSH: %w", ctx.Err())
		case <-time.After(2 * time.Second):
		}
	}

	// Authentication can block on the agent independently of the SSH socket.
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		if agentConn != nil {
			_ = agentConn.Close()
		}
	})
	defer stop()

	connection, channels, requests, err := ssh.NewClientConn(conn, address, sshConfig)
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}

		return nil, fmt.Errorf("SSH handshake: %w", err)
	}

	sshClient := ssh.NewClient(connection, channels, requests)

	return &Client{ssh: sshClient, system: config.System}, nil
}

var _ host.Session = (*Client)(nil)

func (c *Client) files() (*sftp.Client, error) {
	c.filesMu.Lock()
	defer c.filesMu.Unlock()

	if c.fs == nil {
		files, err := sftp.NewClient(c.ssh)
		if err != nil {
			return nil, fmt.Errorf("open SFTP: %w", err)
		}

		c.fs = files
	}

	return c.fs, nil
}

func (c *Client) Close() {
	c.closeOnce.Do(func() {
		_ = c.ssh.Close()
		c.filesMu.Lock()
		defer c.filesMu.Unlock()

		if c.fs != nil {
			_ = c.fs.Close()
		}
	})
}

// DialContext forwards a TCP connection or Unix socket with a bounded dial.
func (c *Client) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if c.system && network == "unix" {
		return c.dialPodman(ctx, address)
	}

	return c.ssh.DialContext(ctx, network, address)
}

func hostVerifier(config Config, address string) (ssh.HostKeyCallback, []string, error) {
	if config.InsecureSkipHostKeyCheck {
		return ssh.InsecureIgnoreHostKey(), nil, nil
	}

	if config.HostKey != "" {
		key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(config.HostKey))
		if err != nil {
			return nil, nil, fmt.Errorf("parse SSH host_key: %w", err)
		}

		algorithms := []string{key.Type()}
		if key.Type() == ssh.KeyAlgoRSA {
			algorithms = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
		}

		return ssh.FixedHostKey(key), algorithms, nil
	}

	filename, err := expandHome(config.KnownHostsFile)
	if err != nil {
		return nil, nil, err
	}

	db, err := knownhosts.NewDB(filename)
	if err != nil {
		return nil, nil, fmt.Errorf("read known_hosts (or configure a trusted host_key): %w", err)
	}

	return db.HostKeyCallback(), db.HostKeyAlgorithms(address), nil
}

func authentication(ctx context.Context, filename, socket string) ([]ssh.AuthMethod, net.Conn, error) {
	if filename != "" {
		filename, err := expandHome(filename)
		if err != nil {
			return nil, nil, err
		}

		pem, err := os.ReadFile(filename)
		if err != nil {
			return nil, nil, fmt.Errorf("read SSH private key: %w", err)
		}
		defer clear(pem)

		key, err := ssh.ParsePrivateKey(pem)
		if err != nil {
			return nil, nil, errors.New("cannot parse SSH private key; load encrypted keys into ssh-agent and omit private_key_file")
		}

		return []ssh.AuthMethod{ssh.PublicKeys(key)}, nil, nil
	}

	if socket == "" {
		return nil, nil, errors.New("set private_key_file or load a key into SSH_AUTH_SOCK")
	}

	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to ssh-agent: %w", err)
	}

	return []ssh.AuthMethod{ssh.PublicKeysCallback(agent.NewClient(conn).Signers)}, conn, nil
}
