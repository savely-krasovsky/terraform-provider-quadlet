// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

// Package deployment applies a configuration tree to a Podman host.
package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

type unitManager interface {
	Reload(context.Context) error
	Enable(context.Context, []string) error
	Disable(context.Context, []string) error
	Loaded(context.Context, []string) ([]string, error)
	UnitSources(context.Context, []string) (map[string]string, error)
	Active(context.Context, string) (bool, error)
	Stop(context.Context, []string) error
	Restart(context.Context, []string) error
	TryRestart(context.Context, []string) error
}

type engineHost interface {
	host.Files
	host.Runner
}

// Engine manages a named deployment. Only writes require a systemd manager.
type Engine struct {
	Host  engineHost
	Units unitManager
	Paths Paths
	Name  string
	ID    string
}

type Paths struct {
	Config string
	State  string
	System bool
}

// Prepare creates the deployment directories before the first write lock.
func (e Engine) Prepare(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	h, p := e.Host, e.Paths
	if err := h.CheckPath(p.Config); err != nil {
		return err
	}

	info, err := h.Stat(p.Config)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := h.Mkdir(p.Config, 0755); err != nil {
			return err
		}
	case err != nil:
		return err
	case !info.IsDir():
		return fmt.Errorf("configuration path is not a directory: %s", p.Config)
	}

	return h.Mkdir(p.State, 0700)
}

func readJSON(h host.Files, name string, target any) (bool, error) {
	data, err := h.ReadFile(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	if err := json.Unmarshal(data, target); err != nil {
		return true, fmt.Errorf("invalid deployment record %s", name)
	}

	return true, nil
}

func writeJSON(ctx context.Context, h host.Files, name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}

	return h.WriteFile(ctx, name, data, 0600)
}
