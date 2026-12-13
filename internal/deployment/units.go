// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package deployment

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/quadlet"
)

// A generated name may shadow a vendor unit without any file collision in
// /etc. Check both installed unit files and transient or aliased loaded units
// before reserving ownership or stopping anything.
func (e Engine) checkSystemUnits(ctx context.Context, names []string, previous ownership) error {
	sources, err := e.Units.UnitSources(ctx, names)
	if err != nil {
		return err
	}

	for unit, source := range sources {
		file, underConfig := strings.CutPrefix(source, e.Paths.Config+"/")
		if !underConfig || !slices.Contains(previous.Units, unit) || !slices.Contains(previous.Files, file) {
			return fmt.Errorf("system unit %q conflicts with existing source %q", unit, source)
		}
	}

	loaded, err := e.Units.Loaded(ctx, names)
	if err != nil {
		return err
	}

	for _, unit := range loaded {
		if !slices.Contains(previous.Units, unit) {
			return fmt.Errorf("system unit %q is already loaded outside this deployment", unit)
		}
	}

	return nil
}

func (e Engine) applyUnits(ctx context.Context, desired Payload, owned, previouslyEnabled []string, activate bool) error {
	if activate {
		// Retired units were disabled before their files were removed. Reset the
		// remaining links so edits to native [Install] sections are reconciled.
		disable := slices.DeleteFunc(slices.Clone(previouslyEnabled), func(unit string) bool {
			_, native := desired.Files[quadlet.NativeDir(true)+unit]
			return !slices.Contains(owned, unit) || (e.Paths.System && !native)
		})
		if err := e.Units.Disable(ctx, disable); err != nil {
			return err
		}
	}

	if err := e.Units.Enable(ctx, desired.Enable); err != nil {
		return err
	}

	// Enable/DisableUnitFiles change links on disk, not the manager's loaded
	// dependency graph. Reload after both files and links are in their final form.
	if err := e.Units.Reload(ctx); err != nil {
		return err
	}

	if !activate {
		return nil
	}

	if e.Paths.System {
		if err := e.resolveActivation(ctx, &desired, owned); err != nil {
			return err
		}
	}

	if err := e.Units.Restart(ctx, desired.Restart); err != nil {
		return err
	}

	return e.Units.TryRestart(ctx, desired.TryRestart)
}

// Quadlet uses %N for the container name. Starting by an alias can leave
// ExecStop pointing at the wrong container after that alias is removed.
func (e Engine) resolveActivation(ctx context.Context, desired *Payload, owned []string) error {
	for _, names := range []*[]string{&desired.Restart, &desired.TryRestart} {
		if len(*names) == 0 {
			continue
		}

		primary, err := e.Units.Loaded(ctx, *names)
		if err != nil {
			return err
		}

		if len(primary) != len(*names) {
			return fmt.Errorf("cannot resolve all system units after reload: %v", *names)
		}

		*names = unique(primary)
	}

	desired.TryRestart = slices.DeleteFunc(desired.TryRestart, func(name string) bool {
		return slices.Contains(desired.Restart, name)
	})

	return desired.validateOwnership(owned)
}

// Stop retired units while their original ExecStop commands are still loaded.
// A native unit replacing a Quadlet (or vice versa) also retires its predecessor.
func (e Engine) removeUnits(ctx context.Context, previous ownership, keep []string, next *Payload) error {
	retired := make([]string, 0, len(previous.Units))
	for _, unit := range previous.Units {
		if slices.Contains(keep, unit) {
			native := quadlet.NativeDir(true) + unit

			_, willBeNative := next.Files[native]
			if !e.Paths.System || willBeNative == slices.Contains(previous.Files, native) {
				continue
			}
		}

		retired = append(retired, unit)
	}

	if len(retired) == 0 {
		return nil
	}

	present, err := e.Units.Loaded(ctx, retired)
	if err != nil {
		return err
	}

	if e.Paths.System {
		// systemd resolves aliases to the primary unit name. Removing only
		// an alias must not stop the service that still has a definition.
		present = slices.DeleteFunc(unique(present), func(unit string) bool {
			return !slices.Contains(retired, unit)
		})

		if err := e.preserveActive(ctx, present, next); err != nil {
			return err
		}
	}

	if err := e.disableNative(ctx, retired, previous.Files); err != nil {
		return err
	}

	if len(present) == 0 {
		return nil
	}

	return e.Units.Stop(ctx, present)
}

// try-restart would see the replacement as inactive after we explicitly stop
// its predecessor. Remember this for activation only, leaving the digest intact.
func (e Engine) preserveActive(ctx context.Context, stopping []string, next *Payload) error {
	for _, unit := range stopping {
		if !slices.Contains(next.TryRestart, unit) {
			continue
		}

		active, err := e.Units.Active(ctx, unit)
		if err != nil {
			return err
		}

		if active {
			next.Restart = append(slices.Clip(next.Restart), unit)
			next.TryRestart = slices.DeleteFunc(slices.Clone(next.TryRestart), func(name string) bool { return name == unit })
		}
	}

	return nil
}

func (e Engine) disableNative(ctx context.Context, units, files []string) error {
	var native []string

	for _, unit := range units {
		if slices.Contains(files, quadlet.NativeDir(e.Paths.System)+unit) {
			native = append(native, unit)
		}
	}

	if len(native) == 0 {
		return nil
	}

	return e.Units.Disable(ctx, native)
}
