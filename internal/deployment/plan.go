// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/quadlet"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/systemd"
)

const quadletDir = "containers/systemd/"

// Payload has one activation boundary: every file and trigger belongs to the
// deployment as a whole.
type Payload struct {
	Files      map[string]string `json:"files"`
	Restart    []string          `json:"restart,omitempty"`
	TryRestart []string          `json:"try_restart,omitempty"`
	Enable     []string          `json:"enable,omitempty"`
	Triggers   map[string]string `json:"triggers,omitempty"`
}

var (
	quadletSource = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.(artifact|build|container|image|kube|network|pod|volume)$`)
	managedPath   = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)
)

// Digest identifies the files, triggers and activation policy in a deployment.
func (p Payload) Digest() string {
	data, _ := json.Marshal(p) // Payload contains only JSON-serializable fields.
	sum := sha256.Sum256(data)

	return hex.EncodeToString(sum[:])
}

// Plans and ownership records must agree on which paths the scope can manage.
func validatePath(file string, files []string, system bool) error {
	if !managedPath.MatchString(file) || !fs.ValidPath(file) || file == "." {
		return fmt.Errorf("invalid managed path: %q", file)
	}

	if system {
		return validateSystemPath(file, files)
	}

	if path.Dir(file)+"/" == quadlet.NativeDir(false) {
		return systemd.ValidateUnit(path.Base(file))
	}

	return nil
}

// The system configuration root is /etc. Accept only concrete definitions and
// their own drop-ins. A name ending in a dash also affects other units with
// that prefix. In particular, never write into containers/systemd/users.
func validateSystemPath(file string, files []string) error {
	source := file
	if parent, dropIn := strings.CutSuffix(path.Dir(file), ".d"); dropIn {
		if path.Ext(file) != ".conf" || !slices.Contains(files, parent) ||
			strings.HasSuffix(strings.TrimSuffix(parent, path.Ext(parent)), "-") {
			return fmt.Errorf("system drop-in %q requires its own non-prefix unit file", file)
		}

		source = parent
	}

	switch path.Dir(source) + "/" {
	case quadletDir:
		if quadletSource.MatchString(path.Base(source)) {
			return nil
		}
	case quadlet.NativeDir(true):
		return systemd.ValidateUnit(path.Base(source))
	}

	return fmt.Errorf("invalid system path %q: expected a Quadlet in containers/systemd/ or a native unit in systemd/system/", file)
}

// Validate checks the configured paths and activation policy before staging.
func (p Payload) Validate(system bool) error {
	nativeDir := quadlet.NativeDir(system)
	files := slices.Sorted(maps.Keys(p.Files))

	for _, file := range files {
		if err := validatePath(file, files, system); err != nil {
			return err
		}

		for parent := path.Dir(file); parent != "."; parent = path.Dir(parent) {
			if _, exists := p.Files[parent]; exists {
				return fmt.Errorf("managed paths conflict: %s and %s", parent, file)
			}
		}
	}

	for _, list := range []struct {
		name  string
		units []string
	}{{"restart", p.Restart}, {"try_restart", p.TryRestart}, {"enable", p.Enable}} {
		seen := map[string]bool{}

		for _, unit := range list.units {
			if err := systemd.ValidateUnit(unit); err != nil {
				return err
			}

			if seen[unit] {
				return fmt.Errorf("unit %q appears more than once in %s", unit, list.name)
			}

			seen[unit] = true
			if list.name == "enable" {
				if _, native := p.Files[nativeDir+unit]; !native {
					return fmt.Errorf("enable requires a native file at %s%s; Quadlet enablement belongs in [Install]", nativeDir, unit)
				}
			}
		}
	}

	for _, unit := range p.Restart {
		if slices.Contains(p.TryRestart, unit) {
			return fmt.Errorf("unit %q appears in both restart and try_restart", unit)
		}
	}

	return nil
}

func (p Payload) validateOwnership(units []string) error {
	for _, unit := range slices.Concat(p.Restart, p.TryRestart, p.Enable) {
		if !slices.Contains(units, unit) {
			return fmt.Errorf("activation refers to unowned unit %q: no native file or generated unit", unit)
		}
	}

	return nil
}
