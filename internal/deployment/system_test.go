// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package deployment

import (
	"context"
	"errors"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func systemFixture(t *testing.T, host *fakeHost) (Engine, *fakeUnits, Payload) {
	t.Helper()

	units := &fakeUnits{missing: []string{"app.service", "boot.target"}}
	engine := Engine{
		Host: host, Units: units,
		Name: "apps", ID: "system-owner",
		Paths: Paths{Config: path.Join(host.root, "etc"), State: path.Join(host.root, "var/lib/terraform-quadlet"), System: true},
	}
	require.NoError(t, engine.Prepare(t.Context()))

	payload := Payload{
		Files: map[string]string{
			"containers/systemd/app.container":                "[Container]\nImage=example.invalid/app:1\n",
			"containers/systemd/app.container.d/restart.conf": "[Service]\nRestart=on-failure\n",
			"systemd/system/boot.target":                      "[Unit]\nWants=app.service\n[Install]\nWantedBy=multi-user.target\n",
			"systemd/system/boot.target.d/description.conf":   "[Unit]\nDescription=My app\n",
		},
		Restart: []string{"app.service"},
		Enable:  []string{"boot.target"},
	}

	return engine, units, payload
}

func TestSystemAndUserDeploymentsWithTheSameName(t *testing.T) {
	t.Parallel()

	user, host, userUnits, userPayload := fixture(t)
	system, units, desired := systemFixture(t, host)
	ctx := t.Context()
	require.NoError(t, apply(ctx, user, userPayload))
	require.Contains(t, host.calls[0], "--user")
	require.NoError(t, apply(ctx, system, desired))
	require.NotContains(t, host.calls[1], "--user")
	require.Equal(t, []string{"boot.target"}, units.enabled)
	require.Equal(t, []string{"app.service"}, units.restarted)

	id, snapshot, err := system.Lookup(ctx)
	require.NoError(t, err)
	require.Equal(t, system.ID, id)
	require.Equal(t, []string{"app.service", "boot.target"}, snapshot.Units)
	require.Equal(t, desired.Files, snapshot.Files)
	require.Equal(t, desired.Digest(), snapshot.Revision)

	units.missing = nil
	units.sources = map[string]string{"app.service": path.Join(system.Paths.Config, "containers/systemd/app.container"), "boot.target": path.Join(system.Paths.Config, "systemd/system/boot.target")}
	units.restarted, host.installed = nil, nil

	require.NoError(t, apply(ctx, system, desired))
	require.Empty(t, units.restarted)
	require.Empty(t, host.installed)

	delete(desired.Files, "systemd/system/boot.target")
	delete(desired.Files, "systemd/system/boot.target.d/description.conf")

	desired.Enable = nil
	desired.Files["containers/systemd/app.container"] = "[Container]\nImage=example.invalid/app:2\n"
	units.failRestart = true

	require.ErrorContains(t, apply(ctx, system, desired), "restart failed")
	require.Contains(t, units.stopped, "boot.target")
	require.Contains(t, units.disabled, "boot.target")
	require.NoFileExists(t, path.Join(system.Paths.Config, "systemd/system/boot.target"))
	require.NoFileExists(t, path.Join(system.Paths.Config, "systemd/system/boot.target.d/description.conf"))

	units.missing = []string{"boot.target"}
	delete(units.sources, "boot.target")

	units.failRestart = false

	require.NoError(t, apply(ctx, system, desired))
	require.Equal(t, []string{"app.service"}, units.restarted)
	require.NoError(t, system.Delete(ctx))
	// Retry must also clean up dangling enable links when the native file is gone.
	require.Equal(t, []string{"boot.target", "boot.target"}, units.disabled)
	require.Contains(t, units.stopped, "app.service")
	require.NoFileExists(t, path.Join(system.stateDir(), recordFile))

	for file := range desired.Files {
		require.NoFileExists(t, path.Join(system.Paths.Config, file))
	}

	unchanged, err := user.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, userPayload.Files, unchanged.Files)
	require.Empty(t, userUnits.stopped)
	require.Empty(t, userUnits.disabled)
}

func TestSystemManagedPaths(t *testing.T) {
	t.Parallel()

	for _, file := range []string{
		"passwd", "sudoers.d/example", "app/settings.conf", "/etc/systemd/system/app.service",
		"systemd/user/app.service", "systemd/system/../system/app.service", "systemd/system/unrelated.conf",
		"systemd/system/boot.target.wants/app.service", "systemd/system/other.service.d/override.conf",
		"containers/systemd/users/app.container", "containers/systemd/users/1000/app.container",
		"containers/systemd/container.d/all.conf", "containers/systemd/other.container.d/override.conf",
		"containers/systemd/app-.container.d/prefix.conf", "systemd/system/boot-.target.d/prefix.conf",
	} {
		payload := Payload{Files: map[string]string{file: "", "containers/systemd/app-.container": "", "systemd/system/boot-.target": ""}}
		require.Error(t, payload.Validate(true), file)
	}

	payload := Payload{Files: map[string]string{"systemd/system/app.service": ""}, Enable: []string{"app.service"}}
	require.NoError(t, payload.Validate(true))
	require.ErrorContains(t, payload.Validate(false), "systemd/user/app.service")
}

func TestSystemRejectsUnmanagedFilesAndUnitsBeforeClaiming(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		path string
	}{
		{"installed unit", "/usr/lib/systemd/system/app.service"},
		{"generated unit", "/run/systemd/generator/app.service"},
		{"loaded unit", ""},
		{"existing source", "containers/systemd/app.container"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			host := &fakeHost{root: t.TempDir()}
			engine, units, payload := systemFixture(t, host)

			switch {
			case path.IsAbs(tc.path):
				units.sources = map[string]string{"app.service": tc.path}
			case tc.path == "":
				units.missing = []string{"boot.target"}
			default:
				require.NoError(t, host.Upload(path.Join(engine.Paths.Config, tc.path), []byte(payload.Files[tc.path]), 0644))
			}

			result, err := engine.Apply(t.Context(), payload)
			require.Error(t, err)
			require.False(t, result.Claimed)
			require.NoFileExists(t, path.Join(engine.stateDir(), recordFile))
			require.Empty(t, host.installed)
			require.Empty(t, units.restarted)
		})
	}
}

func TestSystemRejectsUnsafeOwnershipDuringRefreshAndDestroy(t *testing.T) {
	t.Parallel()

	host := &fakeHost{root: t.TempDir()}
	engine, units, payload := systemFixture(t, host)
	ctx := t.Context()
	require.NoError(t, apply(ctx, engine, payload))

	valid, err := engine.readRecord(engine.stateDir())
	require.NoError(t, err)

	for _, corrupt := range []record{
		{Version: 3, ID: engine.ID, ownership: valid.ownership},
		{Version: 3, ID: engine.ID, System: true, ownership: ownership{Files: []string{"passwd"}}},
	} {
		require.NoError(t, writeJSON(ctx, host, path.Join(engine.stateDir(), recordFile), corrupt))

		_, err := engine.Read(ctx)
		require.Error(t, err)

		_, _, err = engine.Lookup(ctx)
		require.Error(t, err)
		require.Error(t, engine.Delete(ctx))
	}

	require.NoError(t, engine.writeRecord(ctx, valid))

	units.sources = map[string]string{"app.service": "/usr/lib/systemd/system/app.service"}

	require.ErrorContains(t, engine.Delete(ctx), "conflicts")

	units.sources["app.service"] = "/run/containers/systemd/another.container"

	require.ErrorContains(t, engine.Delete(ctx), "conflicts")

	units.sources = nil

	source := path.Join(engine.Paths.Config, "containers/systemd/app.container")
	require.NoError(t, os.Rename(source, source+".bak"))
	require.NoError(t, os.Symlink(source+".bak", source))
	require.ErrorContains(t, engine.Delete(ctx), "symlink")
	require.Empty(t, units.disabled)
	require.Empty(t, units.stopped)
	require.FileExists(t, source+".bak")
	require.FileExists(t, path.Join(engine.stateDir(), recordFile))
}

func TestSystemReplacesNativeWithQuadlet(t *testing.T) {
	t.Parallel()

	host := &fakeHost{root: t.TempDir()}
	engine, units, _ := systemFixture(t, host)
	ctx := t.Context()
	native := Payload{
		Files:  map[string]string{"systemd/system/app.service": "[Service]\nExecStart=/bin/true\n[Install]\nWantedBy=multi-user.target\n"},
		Enable: []string{"app.service"},
	}
	require.NoError(t, apply(ctx, engine, native))

	units.missing = nil
	units.sources = map[string]string{"app.service": path.Join(engine.Paths.Config, "systemd/system/app.service")}

	generated := Payload{
		Files: map[string]string{"containers/systemd/app.container": "[Container]\nImage=example.invalid/app:1\n"},
	}
	require.NoError(t, apply(ctx, engine, generated))
	require.Equal(t, []string{"app.service"}, units.disabled)
	require.Equal(t, []string{"app.service"}, units.stopped)
	require.NoFileExists(t, path.Join(engine.Paths.Config, "systemd/system/app.service"))
	require.FileExists(t, path.Join(engine.Paths.Config, "containers/systemd/app.container"))

	// Preserve an active try-restart even though switching back requires
	// stopping the container with its original ExecStop before daemon-reload.
	units.active = []string{"app.service"}
	units.sources["app.service"] = path.Join(engine.Paths.Config, "containers/systemd/app.container")
	native.TryRestart = []string{"app.service"}
	revision := native.Digest()
	require.NoError(t, apply(ctx, engine, native))
	require.Equal(t, []string{"app.service", "app.service"}, units.stopped)
	require.Equal(t, []string{"app.service"}, units.restarted)
	require.Empty(t, units.conditional)
	require.Equal(t, []string{"app.service"}, native.TryRestart)

	snapshot, err := engine.Read(ctx)
	require.NoError(t, err)
	require.Equal(t, revision, snapshot.Revision)
}

func TestSystemRestoresSELinuxLabelsBeforeActivationAndRetries(t *testing.T) {
	t.Parallel()

	user, host, _, userPayload := fixture(t)
	system, units, payload := systemFixture(t, host)
	ctx := t.Context()
	require.NoError(t, host.Upload(path.Join(host.root, "sys/fs/selinux/enforce"), []byte("1"), 0644))

	host.restoreError = errors.New("cannot restore labels")

	require.NoError(t, apply(ctx, user, userPayload))
	require.ErrorContains(t, apply(ctx, system, payload), "cannot restore labels")
	require.Zero(t, units.reloads)
	require.Empty(t, units.enabled)

	host.restoreError, host.installed = nil, nil

	require.NoError(t, apply(ctx, system, payload))
	require.Empty(t, host.installed)
	require.Equal(t, []string{"app.service"}, units.restarted)

	var restores []string

	for _, command := range host.calls {
		if strings.HasPrefix(command, "restorecon ") {
			restores = append(restores, command)
		}
	}

	require.Len(t, restores, 2)
	require.Equal(t, restores[0], restores[1])

	for name := range payload.Files {
		require.Contains(t, restores[0], path.Join(system.Paths.Config, name))
	}
}

type systemAliasUnits struct{ *fakeUnits }

func (systemAliasUnits) Loaded(context.Context, []string) ([]string, error) {
	return []string{"app.service"}, nil
}

func TestRetiringOnlyAnAliasDoesNotStopTheService(t *testing.T) {
	t.Parallel()

	before := ownership{Units: []string{"app.service", "alias.service"}}
	after := ownership{Units: []string{"app.service"}}

	for _, system := range []bool{false, true} {
		units := systemAliasUnits{&fakeUnits{}}
		engine := Engine{Units: units, Paths: Paths{System: system}}
		require.NoError(t, engine.removeUnits(t.Context(), before, after.Units, &Payload{}))
		require.Empty(t, units.stopped, "system=%t", system)
	}
}

func TestSystemAliasActivationUsesOwnedPrimary(t *testing.T) {
	t.Parallel()

	engine, units, _ := systemFixture(t, &fakeHost{root: t.TempDir()})
	engine.Units = systemAliasUnits{units}
	owned := []string{"app.service", "alias.service"}
	desired := Payload{Restart: []string{"alias.service"}, TryRestart: []string{"app.service"}}
	require.NoError(t, engine.applyUnits(t.Context(), desired, owned, nil, true))
	require.Equal(t, []string{"app.service"}, units.restarted)
	require.Empty(t, units.conditional)

	units.restarted = nil

	require.ErrorContains(t, engine.applyUnits(t.Context(), desired, []string{"alias.service"}, nil, true), "unowned")
	require.Empty(t, units.restarted)
}
