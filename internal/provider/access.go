// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"time"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/deployment"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/podman"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/systemd"
)

// access composes feature adapters over one session per resource operation.
type access struct {
	scope        scope
	open         func(context.Context) (host.Session, error)
	timeout      time.Duration
	podmanSocket string
	systemdBus   string
}

type secretClient interface {
	Create(context.Context, string, string, string, string) (string, error)
	Inspect(context.Context, string) (*podman.Secret, error)
	Remove(context.Context, string) error
}

type secretAccess interface {
	secrets(context.Context, func(context.Context, secretClient) error) error
}

func (a *access) withHost(ctx context.Context, fn func(context.Context, host.Session) error) error {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	client, err := a.open(ctx)
	if err != nil {
		return err
	}

	stop := context.AfterFunc(ctx, client.Close)
	defer func() { stop(); client.Close() }()

	if a.scope == systemScope {
		uid, err := host.UserID(ctx, client)
		if err != nil {
			return fmt.Errorf("check effective uid for system scope: %w", err)
		}

		if uid != 0 {
			return fmt.Errorf("system scope requires root privileges, got uid %d: run locally as root or connect directly as root over SSH", uid)
		}
	}

	return fn(ctx, client)
}

func (a *access) secrets(ctx context.Context, fn func(context.Context, secretClient) error) error {
	return a.withHost(ctx, func(ctx context.Context, session host.Session) error {
		socket := a.podmanSocket
		if socket == "" && a.scope == systemScope {
			socket = "/run/podman/podman.sock"
		}

		if socket == "" {
			uid, err := host.UserID(ctx, session)
			if err != nil {
				return err
			}

			socket = fmt.Sprintf("/run/user/%d/podman/podman.sock", uid)
		}

		client := podman.Connect(ctx, socket, session.DialContext)
		defer client.Close()

		return fn(ctx, client)
	})
}

// engine lets refresh and import read concurrently. Writes take an exclusive
// lease on the same lock file so readers see a complete snapshot.
func (a *access) engine(ctx context.Context, write bool, fn func(context.Context, deployment.Engine) error) error {
	return a.withHost(ctx, func(ctx context.Context, session host.Session) error {
		system := a.scope == systemScope

		dirs, err := systemd.ResolveDirectories(ctx, session, system)
		if err != nil {
			return err
		}

		paths := deployment.Paths{Config: dirs.Config, State: path.Join(dirs.State, "terraform-quadlet"), System: system}

		engine := deployment.Engine{Host: session, Paths: paths}
		if write {
			if err := engine.Prepare(ctx); err != nil {
				return err
			}
		} else if _, err := session.Stat(paths.State); errors.Is(err, fs.ErrNotExist) {
			return fn(ctx, engine)
		} else if err != nil {
			return err
		}

		ctx, release, err := session.Lock(ctx, path.Join(paths.State, "config.lock"), write)
		if err != nil {
			return err
		}
		defer release()

		if write {
			uid := 0
			if !system {
				uid, err = host.UserID(ctx, session)
				if err != nil {
					return err
				}
			}

			manager, err := systemd.Connect(ctx, uid, a.systemdBus, system, session.OpenBus)
			if err != nil {
				return err
			}
			defer manager.Close()

			engine.Units = manager
		}

		return fn(ctx, engine)
	})
}
