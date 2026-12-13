// Copyright Savely Krasovsky 2026
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/stretchr/testify/require"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/deployment"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
)

func scopedServer(t *testing.T, target scope) (tfprotov6.ProviderServer, *tfprotov6.GetProviderSchemaResponse) {
	t.Helper()

	user := "homelab"
	if target == systemScope {
		user = "root"
	}

	srv, schema := server(t)
	_, config := object(t, schema.Provider, map[string]any{
		"host": "example.invalid", "user": user, "private_key_file": filepath.Join(t.TempDir(), "absent"),
		"scope": string(target),
	})
	resp, err := srv.ConfigureProvider(t.Context(), &tfprotov6.ConfigureProviderRequest{Config: config})
	require.NoError(t, err)
	require.Empty(t, resp.Diagnostics)

	return srv, schema
}

// Even when refresh is skipped, a provider alias change must not recreate,
// update or remove the resource in a different manager or Podman store.
func TestRejectScopeChangeBeforeHostAccess(t *testing.T) {
	t.Parallel()

	for _, target := range []scope{userScope, systemScope} {
		t.Run(string(target), func(t *testing.T) {
			t.Parallel()

			owner := systemScope.newOwner()
			if target == systemScope {
				owner = "unprefixed-v044-id"
			}

			srv, schema := scopedServer(t, target)
			for name, resource := range schema.ResourceSchemas {
				typ, state := object(t, resource, map[string]any{"name": "shared", "id": owner})
				absent := nullOf(t, typ)
				read, err := srv.ReadResource(t.Context(), &tfprotov6.ReadResourceRequest{TypeName: name, CurrentState: state})
				require.NoError(t, err)
				require.Len(t, read.Diagnostics, 1)
				require.Equal(t, "Provider scope mismatch", read.Diagnostics[0].Summary)

				for _, next := range []*tfprotov6.DynamicValue{state, absent} {
					plan, err := srv.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
						TypeName: name, PriorState: state, ProposedNewState: next, Config: next,
					})
					require.NoError(t, err)
					require.Len(t, plan.Diagnostics, 1)
					require.Equal(t, "Provider scope mismatch", plan.Diagnostics[0].Summary)

					apply, err := srv.ApplyResourceChange(t.Context(), &tfprotov6.ApplyResourceChangeRequest{
						TypeName: name, PriorState: state, PlannedState: next, Config: next,
					})
					require.NoError(t, err)
					require.Len(t, apply.Diagnostics, 1)
					require.Equal(t, "Provider scope mismatch", apply.Diagnostics[0].Summary)
				}
			}
		})
	}
}

func TestNativeEnableUsesConfiguredScope(t *testing.T) {
	t.Parallel()

	const name = "quadlet_deployment"

	srv, schema := server(t)
	resource := schema.ResourceSchemas[name]
	values := map[string]any{
		"name": "shared", "files": stringMap("systemd/system/app.service", "[Service]\nExecStart=/bin/true\n"),
		"enable": []tftypes.Value{tftypes.NewValue(tftypes.String, "app.service")},
	}
	typ, config := object(t, resource, values)
	validate, err := srv.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{TypeName: name, Config: config})
	require.NoError(t, err)
	require.Empty(t, validate.Diagnostics)

	system, _ := scopedServer(t, systemScope)
	planConfig(t, system, nullOf(t, typ), config, config)

	user, _ := scopedServer(t, userScope)
	plan, err := user.PlanResourceChange(t.Context(), &tfprotov6.PlanResourceChangeRequest{
		TypeName: name, PriorState: nullOf(t, typ), ProposedNewState: config, Config: config,
	})
	require.NoError(t, err)
	require.Len(t, plan.Diagnostics, 1)
	require.Contains(t, plan.Diagnostics[0].Detail, "systemd/user/app.service")

	values["files"] = stringMap("systemd/system/app.service", "", "passwd", "")
	_, invalid := object(t, resource, values)
	validate, err = srv.ValidateResourceConfig(t.Context(), &tfprotov6.ValidateResourceConfigRequest{TypeName: name, Config: invalid})
	require.NoError(t, err)
	require.Len(t, validate.Diagnostics, 1)
	require.Contains(t, validate.Diagnostics[0].Detail, "passwd")
}

func TestSystemAccessRequiresRoot(t *testing.T) {
	t.Parallel()

	a := access{scope: systemScope, timeout: time.Second, open: func(context.Context) (host.Session, error) {
		return &limitedSession{closed: make(chan struct{}), run: func(_ context.Context, cmd host.Command) ([]byte, error) {
			require.Equal(t, "id", cmd.Name)
			require.Equal(t, []string{"-u"}, cmd.Args)

			return []byte("1000\n"), nil
		}}, nil
	}}
	for _, write := range []bool{false, true} {
		err := a.engine(t.Context(), write, func(context.Context, deployment.Engine) error {
			t.Fatal("accessed a system deployment without root")
			return nil
		})
		require.ErrorContains(t, err, "requires root")
	}

	err := a.secrets(t.Context(), func(context.Context, secretClient) error {
		t.Fatal("accessed system secrets without root")
		return nil
	})
	require.ErrorContains(t, err, "requires root")
}

func TestPodmanSocketByScope(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		target              scope
		uid, override, want string
	}{
		{userScope, "1001", "", "/run/user/1001/podman/podman.sock"},
		{systemScope, "0", "", "/run/podman/podman.sock"},
		{systemScope, "0", "/custom/api.sock", "/custom/api.sock"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()

			observed := make(chan string, 1)
			dialError := errors.New("test socket")
			s := &limitedSession{
				closed: make(chan struct{}),
				run:    func(context.Context, host.Command) ([]byte, error) { return []byte(tc.uid), nil },
				dial: func(_ context.Context, network, address string) (net.Conn, error) {
					observed <- network + ":" + address
					return nil, dialError
				},
			}
			a := access{scope: tc.target, podmanSocket: tc.override, timeout: time.Second,
				open: func(context.Context) (host.Session, error) { return s, nil }}
			err := a.secrets(t.Context(), func(ctx context.Context, c secretClient) error {
				_, err := c.Inspect(ctx, "shared")
				return err
			})
			require.ErrorIs(t, err, dialError)
			require.Equal(t, "unix:"+tc.want, <-observed)
		})
	}
}
