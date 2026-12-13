# Examples

- [User and system deployments](provider/provider.tf) run the same Quadlet under
  two SSH accounts. The `quadlet.user` alias connects as `homelab` and
  `quadlet.system` connects directly as `root` with a dedicated key.
- [Independent stacks](independent-stacks) share a network while each
  application can be updated separately.

## Host requirements

The target needs Podman with Quadlet and a running systemd manager. Drop-ins
and `.pod` files require Podman 5.0+. Only secrets require a Podman API socket.

| Setting | `user` (default) | `system` |
| --- | --- | --- |
| Quadlets | `$XDG_CONFIG_HOME/containers/systemd` | `/etc/containers/systemd` |
| Native units | `$XDG_CONFIG_HOME/systemd/user` | `/etc/systemd/system` |
| Records and lock | `$XDG_STATE_HOME/terraform-quadlet` | `/var/lib/terraform-quadlet` |
| Typical `WantedBy=` | `default.target` | `multi-user.target` |

SSH requires SFTP with POSIX rename, `flock`, `install`, `sync` and
`systemd-stdio-bridge`. The provider verifies host keys by default.
For secrets, SSH forwards the user socket directly or runs
`podman system dial-stdio` for the system socket.

For local access, set `transport = "local"` and omit SSH arguments.
System scope requires UID 0 even for refresh and import. Use trusted unit
definitions because they can run arbitrary commands as root. On SELinux
hosts the provider runs `restorecon` on installed system files.
