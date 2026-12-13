# Terraform Provider for Quadlet

Manage Podman Quadlets, native systemd units and Podman secrets over SSH or
locally on Linux. Requires Terraform or OpenTofu 1.11+.

## Quick start

This example runs nginx with rootless Podman and the local systemd user manager.

```hcl
terraform {
  required_providers {
    quadlet = {
      source  = "savely-krasovsky/quadlet"
      version = "~> 0.5.0"
    }
  }
}

provider "quadlet" {
  transport = "local"
}

resource "quadlet_deployment" "app" {
  name = "app"
  files = {
    "containers/systemd/app.container" = <<-UNIT
      [Container]
      Image=docker.io/library/nginx:stable
      [Install]
      WantedBy=default.target
    UNIT
  }
  restart = ["app.service"]
}
```

The default `user` scope uses the target account's configuration directory.
For system services, set `scope = "system"` and run locally as root or connect
directly as root over SSH. See [host requirements](examples/README.md) and
[using both scopes](examples/provider/provider.tf).

- [Provider settings](docs/index.md) cover SSH, local access and socket paths.
- [`quadlet_deployment`](docs/resources/deployment.md) groups files and units.
  Use [separate deployments](examples/independent-stacks) for independent updates.
- [`quadlet_podman_secret`](docs/resources/podman_secret.md) keeps secret values
  out of state. Terraform stores deployment files in state.

## Development

Use Go 1.27.0 with golangci-lint 2.13.2. Run `make build check` to build and
test, `make testacc` for acceptance tests and `make generate` to refresh the docs.
The [live smoke test](tests/README.md) requires a disposable VM.
