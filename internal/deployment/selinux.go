// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package deployment

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

// A rename keeps the temporary file's label, but a rule may match only the
// final name. Include unchanged files so a failed relabel is retried on apply.
func (e Engine) restoreContexts(ctx context.Context, files []string) error {
	if len(files) == 0 {
		return nil
	}

	if _, err := e.Host.Stat("/sys/fs/selinux/enforce"); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}

	args := make([]string, 0, len(files)+1)

	args = append(args, "--")
	for _, file := range files {
		args = append(args, path.Join(e.Paths.Config, file))
	}

	if _, err := e.Host.Run(ctx, host.Command{Name: "restorecon", Args: args, CaptureStderr: true}); err != nil {
		return fmt.Errorf("restore SELinux contexts: %w", err)
	}

	return nil
}
