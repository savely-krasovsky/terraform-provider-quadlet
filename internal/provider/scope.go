// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"crypto/rand"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type scope string

const (
	userScope   scope = "user"
	systemScope scope = "system"
	// Legacy IDs are unprefixed rand.Text tokens. Keep those IDs and the
	// resource schema unchanged, including when importing a user resource.
	systemPrefix = "system-"
)

func (s scope) newOwner() string {
	if s == systemScope {
		return systemPrefix + rand.Text()
	}

	return rand.Text()
}

func (s scope) checkOwner(id string) diag.Diagnostics {
	var diagnostics diag.Diagnostics
	if strings.HasPrefix(id, systemPrefix) != (s == systemScope) {
		diagnostics.AddError("Provider scope mismatch", "The resource belongs to a different scope. Restore the original provider configuration and use a separate resource for the other scope.")
	}

	return diagnostics
}

func (s scope) checkState(ctx context.Context, state tfsdk.State) diag.Diagnostics {
	if state.Raw.IsNull() {
		return nil
	}

	var id types.String

	diagnostics := state.GetAttribute(ctx, path.Root("id"), &id)
	if !diagnostics.HasError() {
		diagnostics.Append(s.checkOwner(id.ValueString())...)
	}

	return diagnostics
}
