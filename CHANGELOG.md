## 0.5.0

- Add `scope = "system"` for rootful Quadlets, native systemd units and Podman
  secrets. Run locally as root or connect directly as root over SSH.
- Use separate provider aliases to manage user and system resources on the
  same host. The scopes have independent ownership records and locks, so
  deployments, units and secrets can share names across scopes.
- Keep `user` as the default. Upgrading from 0.4.4 requires no configuration
  or state migration. To move a workload between scopes, create a separate
  resource and retire the original with its original provider.

## 0.4.0

- `quadlet_deployment` manages configuration files and discovered systemd units
  with deployment-wide activation, file drift detection, ownership checks,
  import and recovery after interrupted operations.
- `quadlet_podman_secret` manages write-only secrets with owner labels, rotation
  versions and installation revisions for consumer activation.
- Provider-level host configuration supports verified SSH and local Linux access.
- Quadlet validation uses the host generator, including generated unit aliases.
- Independent application examples and an opt-in live smoke test cover shared
  networking, secret recreation, failed activation recovery and reboot.

## 0.3.0

- `homelab_config` derives `units` and `groups` from `files`.

## 0.1.0

- Add `homelab_config`.
