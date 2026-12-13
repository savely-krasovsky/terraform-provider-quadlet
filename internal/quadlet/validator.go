// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

// Package quadlet validates staged definitions using the host generator.
package quadlet

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/systemd"
)

type generatorHost interface {
	host.Runner
	Stat(string) (fs.FileInfo, error)
	Mkdir(string, fs.FileMode) error
	ReadDir(string) ([]string, error)
}

// NativeDir returns the native unit directory relative to the configuration root.
func NativeDir(system bool) string {
	if system {
		return "systemd/system/"
	}

	return "systemd/user/"
}

// Discover validates the staged Quadlets and returns all generated and native units.
func Discover(ctx context.Context, h generatorHost, stage string, system bool) ([]string, error) {
	_, err := h.Stat(path.Join(stage, "files/containers/systemd"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	if err == nil {
		if err := generate(ctx, h, stage, system); err != nil {
			return nil, err
		}
	}

	var units []string

	for _, directory := range []string{"generated", path.Join("files", NativeDir(system))} {
		names, err := h.ReadDir(path.Join(stage, directory))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		for _, name := range names {
			info, err := h.Stat(path.Join(stage, directory, name))
			if err != nil {
				return nil, err
			}

			if info.IsDir() {
				continue
			}

			if err := systemd.ValidateUnit(name); err != nil {
				return nil, err
			}

			if slices.Contains(units, name) {
				return nil, fmt.Errorf("both a native file and Quadlet generate %s", name)
			}

			units = append(units, name)
		}
	}

	slices.Sort(units)

	return units, nil
}

func generate(ctx context.Context, h generatorHost, stage string, system bool) error {
	generator := ""

	for _, name := range []string{
		"/usr/libexec/podman/quadlet",
		"/usr/lib/systemd/system-generators/podman-system-generator",
	} {
		info, err := h.Stat(name)
		if err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			generator = name

			break
		}
	}

	if generator == "" {
		return fmt.Errorf("cannot find the Podman Quadlet generator on the host")
	}

	generated := path.Join(stage, "generated")
	if err := h.Mkdir(generated, 0700); err != nil {
		return err
	}

	args := []string{"--no-kmsg-log", generated}
	if !system {
		args = append([]string{"--user"}, args...)
	}

	_, err := h.Run(ctx, host.Command{
		Name:          generator,
		Args:          args,
		Env:           []string{"QUADLET_UNIT_DIRS=" + path.Join(stage, "files/containers/systemd")},
		CaptureStderr: true,
	})
	if err != nil {
		return fmt.Errorf("generate Quadlet units: %w", err)
	}

	return nil
}
