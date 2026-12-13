// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

// Package systemd drives a user or system service manager over D-Bus.
package systemd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"

	"github.com/coreos/go-systemd/v22/dbus"
	godbus "github.com/godbus/dbus/v5"
)

type Manager struct {
	conn         *dbus.Conn
	system       bool
	closeStreams []func()
}

// Connect authenticates as uid on the bus opened by the host session.
func Connect(ctx context.Context, uid int, bus string, system bool, open func(context.Context, string, bool) (io.ReadWriteCloser, error)) (*Manager, error) {
	var closeStreams []func()

	conn, err := dbus.NewConnection(func() (*godbus.Conn, error) {
		raw, err := open(ctx, bus, system)
		if err != nil {
			return nil, fmt.Errorf("open systemd bus: %w", err)
		}

		stop := context.AfterFunc(ctx, func() { _ = raw.Close() })

		closeStreams = append(closeStreams, func() { stop(); _ = raw.Close() })

		conn, err := godbus.NewConn(raw)
		if err != nil {
			_ = raw.Close()

			return nil, err
		}

		if err := conn.Auth([]godbus.Auth{godbus.AuthExternal(strconv.Itoa(uid))}); err != nil {
			_ = conn.Close()

			return nil, fmt.Errorf("authenticate to systemd bus: %w", err)
		}

		if err := conn.Hello(); err != nil {
			_ = conn.Close()

			return nil, err
		}

		return conn, nil
	})
	if err != nil {
		for _, closeStream := range closeStreams {
			closeStream()
		}

		return nil, err
	}

	manager := &Manager{conn: conn, system: system, closeStreams: closeStreams}
	// A socket override must not redirect activation to the opposite manager.
	if bus != "" {
		paths, err := conn.GetManagerPropertyContext(ctx, "UnitPath")
		if err != nil {
			manager.Close()
			return nil, fmt.Errorf("check systemd manager unit paths: %w", err)
		}

		if strings.Contains(paths, "/etc/systemd/system") != system {
			manager.Close()
			return nil, fmt.Errorf("systemd_bus %q does not match the configured scope", bus)
		}
	}

	return manager, nil
}

func (m *Manager) Close() {
	m.conn.Close()

	for _, closeStream := range m.closeStreams {
		closeStream()
	}
}

func (m *Manager) Reload(ctx context.Context) error {
	return m.conn.ReloadContext(ctx)
}

func (m *Manager) Enable(ctx context.Context, units []string) error {
	if len(units) == 0 {
		return nil
	}

	_, _, err := m.conn.EnableUnitFilesContext(ctx, units, false, !m.system)

	return err
}

func (m *Manager) Disable(ctx context.Context, units []string) error {
	// Disable also cleans up dangling links after a file disappeared. A
	// missing unit with no remaining links must not abort the rest of a retry.
	for _, unit := range units {
		_, err := m.conn.DisableUnitFilesContext(ctx, []string{unit}, false)
		if err != nil {
			if cause, ok := errors.AsType[godbus.Error](err); ok && cause.Name == "org.freedesktop.systemd1.NoSuchUnit" {
				continue
			}

			return err
		}
	}

	return nil
}

// UnitSources resolves each installed name to its native file or to the
// underlying Quadlet. Different generators can produce the same service name.
func (m *Manager) UnitSources(ctx context.Context, names []string) (map[string]string, error) {
	if len(names) == 0 {
		return nil, nil
	}

	files, err := m.conn.ListUnitFilesByPatternsContext(ctx, nil, names)
	if err != nil {
		return nil, err
	}

	sources := make(map[string]string, len(files))
	for _, file := range files {
		unit := path.Base(file.Path)

		sources[unit] = file.Path
		if path.Dir(file.Path) == "/run/systemd/generator" {
			prop, err := m.conn.GetUnitPropertyContext(ctx, unit, "SourcePath")
			if err != nil {
				return nil, fmt.Errorf("resolve generated unit %s: %w", unit, err)
			}

			sources[unit], _ = prop.Value.Value().(string)
		}
	}

	return sources, nil
}

func (m *Manager) Active(ctx context.Context, unit string) (bool, error) {
	prop, err := m.conn.GetUnitPropertyContext(ctx, unit, "ActiveState")
	if err != nil {
		return false, err
	}

	return prop.Value.Value() == "active" || prop.Value.Value() == "reloading", nil
}

// Loaded returns the units the manager knows, in the given order.
func (m *Manager) Loaded(ctx context.Context, units []string) ([]string, error) {
	if len(units) == 0 {
		return nil, nil
	}

	statuses, err := m.conn.ListUnitsByNamesContext(ctx, units)
	if err != nil {
		return nil, err
	}

	var loaded []string

	for _, status := range statuses {
		if status.LoadState != "not-found" {
			loaded = append(loaded, status.Name)
		}
	}

	return loaded, nil
}

func (m *Manager) Stop(ctx context.Context, units []string) error {
	return m.jobs(ctx, "stop", units, m.conn.StopUnitContext)
}

func (m *Manager) Restart(ctx context.Context, units []string) error {
	return m.jobs(ctx, "restart", units, m.conn.RestartUnitContext)
}

// TryRestart refreshes running on-demand services without starting inactive ones.
func (m *Manager) TryRestart(ctx context.Context, units []string) error {
	return m.jobs(ctx, "try-restart", units, m.conn.TryRestartUnitContext)
}

// jobs queues one job per unit and waits for every one of them, which is what
// systemctl does with several units on one command line.
func (m *Manager) jobs(ctx context.Context, operation string, units []string, submit func(context.Context, string, string, chan<- string) (int, error)) error {
	type job struct {
		unit   string
		result <-chan string
	}

	pending := make([]job, 0, len(units))

	var submitErr error

	for _, unit := range units {
		result := make(chan string, 1)
		if _, err := submit(ctx, unit, "replace", result); err != nil {
			// Keep the deployment locked until already submitted jobs finish.
			submitErr = fmt.Errorf("systemd %s %s: %w", operation, unit, err)
			break
		}

		pending = append(pending, job{unit: unit, result: result})
	}

	var failed []string

	for _, job := range pending {
		select {
		case result := <-job.result:
			if result != "done" && result != "skipped" {
				failed = append(failed, job.unit+": "+result)
			}
		case <-ctx.Done():
			return errors.Join(submitErr, fmt.Errorf("systemd %s %s: %w", operation, job.unit, ctx.Err()))
		}
	}

	if len(failed) > 0 {
		return errors.Join(submitErr, fmt.Errorf("systemd %s failed: %s", operation, strings.Join(failed, "; ")))
	}

	return submitErr
}
