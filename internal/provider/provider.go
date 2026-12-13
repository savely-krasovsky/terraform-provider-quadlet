// Copyright (c) HashiCorp, Inc.
// Copyright (c) 2025, 2026 Savely Krasovsky
// SPDX-License-Identifier: MPL-2.0

package provider

import (
	"context"
	"fmt"
	filepath "path"
	"runtime"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/host"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/local"
	"github.com/savely-krasovsky/terraform-provider-quadlet/internal/remote"
)

var _ provider.Provider = (*deploymentProvider)(nil)

type deploymentProvider struct {
	version string
}

type providerModel struct {
	Scope                    types.String `tfsdk:"scope"`
	Transport                types.String `tfsdk:"transport"`
	PodmanSocket             types.String `tfsdk:"podman_socket"`
	SystemdBus               types.String `tfsdk:"systemd_bus"`
	Host                     types.String `tfsdk:"host"`
	Port                     types.Int64  `tfsdk:"port"`
	User                     types.String `tfsdk:"user"`
	PrivateKeyFile           types.String `tfsdk:"private_key_file"`
	KnownHostsFile           types.String `tfsdk:"known_hosts_file"`
	HostKey                  types.String `tfsdk:"host_key"`
	InsecureSkipHostKeyCheck types.Bool   `tfsdk:"insecure_skip_host_key_check"`
	Timeout                  types.String `tfsdk:"timeout"`
}

func (p *deploymentProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "quadlet"
	resp.Version = p.version
}

func (p *deploymentProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Deploys user or system Quadlets and native systemd units over SSH or locally on Linux. Quadlets are validated with the host's generator. Podman secrets use the Podman API. Requires Terraform 1.11+ or OpenTofu 1.11+.",
		Attributes: map[string]schema.Attribute{
			"scope":         schema.StringAttribute{Optional: true, MarkdownDescription: "Target scope, either user (default, rootless) or system (rootful). System scope requires UID 0 on the target, locally or via direct SSH login. Use separate provider aliases and resources for different scopes. Changing scope on an existing resource is rejected."},
			"transport":     schema.StringAttribute{Optional: true, MarkdownDescription: "Host access: ssh (default) or local. Local requires Linux and runs as the provider process user; SSH arguments must be omitted."},
			"podman_socket": schema.StringAttribute{Optional: true, MarkdownDescription: "Absolute Podman API socket path on the target. Defaults to /run/user/<uid>/podman/podman.sock for user scope or /run/podman/podman.sock for system scope. Used only for Podman secrets."},
			"systemd_bus":   schema.StringAttribute{Optional: true, MarkdownDescription: "Absolute D-Bus socket path on the target for the selected scope. SSH uses systemd-stdio-bridge. Local defaults to /run/user/<uid>/bus or /run/dbus/system_bus_socket."},
			"host": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "SSH hostname or IP address. Required with ssh transport. SSH configuration files are not evaluated.",
			},
			"port": schema.Int64Attribute{
				Optional:            true,
				MarkdownDescription: "SSH port. Defaults to 22.",
			},
			"user": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "SSH login account. Required with ssh transport; omit with local transport.",
			},
			"private_key_file": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Private key path (supports ~/). Omit to use ssh-agent; encrypted keys must be loaded into the agent.",
			},
			"known_hosts_file": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Defaults to ~/.ssh/known_hosts. Unknown or changed keys are rejected.",
			},
			"host_key": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Pinned public host key in authorized_keys format; takes precedence over known_hosts_file.",
			},
			"insecure_skip_host_key_check": schema.BoolAttribute{
				Optional:            true,
				MarkdownDescription: "Disable SSH host key verification. Defaults to false. Accepts unknown and changed server keys, leaving the connection vulnerable to server impersonation. Cannot be combined with host_key or known_hosts_file.",
			},
			"timeout": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Per-operation timeout as a Go duration, including connection retries. Defaults to 15m.",
			},
		},
	}
}

func (p *deploymentProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var model providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)

	if resp.Diagnostics.HasError() {
		return
	}

	for name, value := range map[string]interface{ IsUnknown() bool }{
		"scope":     model.Scope,
		"transport": model.Transport, "podman_socket": model.PodmanSocket, "systemd_bus": model.SystemdBus,
		"host": model.Host, "port": model.Port, "user": model.User, "private_key_file": model.PrivateKeyFile,
		"known_hosts_file": model.KnownHostsFile, "host_key": model.HostKey, "timeout": model.Timeout,
		"insecure_skip_host_key_check": model.InsecureSkipHostKeyCheck,
	} {
		if value.IsUnknown() {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Unknown provider configuration", "the value must be known before the host can be reached")
		}
	}

	if resp.Diagnostics.HasError() {
		return
	}

	transport := model.Transport.ValueString()
	if model.Transport.IsNull() {
		transport = "ssh"
	}

	target := scope(model.Scope.ValueString())
	if model.Scope.IsNull() {
		target = userScope
	}

	if target != userScope && target != systemScope {
		resp.Diagnostics.AddAttributeError(path.Root("scope"), "Invalid scope", "expected user or system")
	}

	a := &access{scope: target, timeout: 15 * time.Minute, podmanSocket: model.PodmanSocket.ValueString(), systemdBus: model.SystemdBus.ValueString()}
	for name, value := range map[string]types.String{"podman_socket": model.PodmanSocket, "systemd_bus": model.SystemdBus} {
		socket := value.ValueString()
		if !value.IsNull() && (!filepath.IsAbs(socket) || filepath.Clean(socket) != socket || socket == "/" || strings.ContainsAny(socket, "\x00\r\n")) {
			resp.Diagnostics.AddAttributeError(path.Root(name), "Invalid socket path", "expected a clean absolute path on the target host")
		}
	}

	switch transport {
	case "ssh":
		config := model.sshConfig(target, &resp.Diagnostics)
		a.open = func(ctx context.Context) (host.Session, error) { return remote.Connect(ctx, config) }

	case "local":
		if runtime.GOOS != "linux" {
			resp.Diagnostics.AddAttributeError(path.Root("transport"), "Unsupported local platform", "local transport requires Linux")
		}

		for name, value := range map[string]interface{ IsNull() bool }{
			"host": model.Host, "port": model.Port, "user": model.User, "private_key_file": model.PrivateKeyFile,
			"known_hosts_file": model.KnownHostsFile, "host_key": model.HostKey,
			"insecure_skip_host_key_check": model.InsecureSkipHostKeyCheck,
		} {
			if !value.IsNull() {
				resp.Diagnostics.AddAttributeError(path.Root(name), "SSH argument with local transport", "omit SSH arguments when transport is local")
			}
		}

		a.open = func(ctx context.Context) (host.Session, error) { return local.Connect(ctx) }

	default:
		resp.Diagnostics.AddAttributeError(path.Root("transport"), "Invalid transport", "expected ssh or local")
	}

	if !model.Timeout.IsNull() {
		duration, err := time.ParseDuration(model.Timeout.ValueString())
		if err != nil || duration <= 0 {
			resp.Diagnostics.AddAttributeError(path.Root("timeout"), "Invalid timeout", "expected a positive Go duration, for example 15m")
		}

		a.timeout = duration
	}

	if resp.Diagnostics.HasError() {
		return
	}

	resp.ResourceData = a
}

func (model providerModel) sshConfig(target scope, diagnostics *diag.Diagnostics) remote.Config {
	config := remote.Config{
		System: target == systemScope,
		Host:   model.Host.ValueString(), Port: 22, User: model.User.ValueString(),
		PrivateKeyFile: model.PrivateKeyFile.ValueString(),
		KnownHostsFile: "~/.ssh/known_hosts", HostKey: model.HostKey.ValueString(),
		InsecureSkipHostKeyCheck: model.InsecureSkipHostKeyCheck.ValueBool(),
	}
	if !model.Port.IsNull() {
		config.Port = int(model.Port.ValueInt64())
	}

	if !model.KnownHostsFile.IsNull() {
		config.KnownHostsFile = model.KnownHostsFile.ValueString()
	}

	if config.InsecureSkipHostKeyCheck && (!model.HostKey.IsNull() || !model.KnownHostsFile.IsNull()) {
		diagnostics.AddAttributeError(path.Root("insecure_skip_host_key_check"), "Conflicting host key configuration", "omit host_key and known_hosts_file when disabling host key verification")
	}

	if strings.TrimSpace(config.Host) == "" {
		diagnostics.AddAttributeError(path.Root("host"), "Invalid host", "host must not be blank with ssh transport")
	}

	if config.Port < 1 || config.Port > 65535 {
		diagnostics.AddAttributeError(path.Root("port"), "Invalid port", fmt.Sprintf("port %d is out of range", config.Port))
	}

	if strings.TrimSpace(config.User) == "" {
		diagnostics.AddAttributeError(path.Root("user"), "Invalid user", "user is required with ssh transport and must not be blank")
	}

	return config
}

func (p *deploymentProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return &deploymentResource{} },
		func() resource.Resource { return &secretResource{} },
	}
}

func (p *deploymentProvider) DataSources(context.Context) []func() datasource.DataSource {
	return nil
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &deploymentProvider{version: version}
	}
}
