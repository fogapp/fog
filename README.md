# Fog

A metalayer for a home server: install Fog on a fresh box, then install, run,
update, back up, and manage every other application through its web UI — your
own git-repo apps and third-party container apps alike.

## Principles

1. **Web UI first** — Fog is the system of record for all app config, and its web UI
   reaches all of it. The same config can be kept as files and applied with the
   [`fog` command](docs/admin-contract.md), for anyone who would sooner not click.
2. **No hidden state** — Fog materializes plain compose files and a Caddyfile; stop
   Fog and everything keeps running.
3. **One app model, many sources** — git-built and image-pulled apps are the same object.
4. **Boring where it matters** — self-update, migrations, and backups are conservative.
5. **One box, one household** — Fog runs on one server. Other machines can lend it
   their hardware, and other households can pair with it, but each Fog is its own.

## What it does

- **Apps** — one declarative spec for image and git sources. Materialized
  compose files, config revisions with rollback, live logs, a web terminal,
  health checks, push-to-deploy, blue-green swaps, worker processes, and
  update polling with manual, notify, or auto policies. Add an app from the
  app store, a repo, or a compose file — or keep every app as a file in a
  repository and [apply it from a terminal](docs/admin-contract.md).
- **Network** — Caddy with wildcard TLS from one domain, a sign-in gate for any
  route, remote access by port forward, Cloudflare Tunnel, or Tailscale, and
  [sealed apps and LAN-only routes](docs/sealed-network.md).
- **Storage** — NAS shares, a managed Postgres shared across apps, and
  **Files**: a plain directory tree with a Finder-grade browser, share links,
  a WebDAV mount, and nightly snapshots. Apps keep their libraries in
  `Files/Apps/<Name>`.
- **Backups** — nightly incremental backups (each night costs what changed,
  every backup restores on its own), a recovery kit for Fog itself, and
  encrypted offsite copies in object storage.
- **People** — household accounts with passkeys, and Fog as the
  [OpenID provider](docs/signin-contract.md) for the apps, so one person signs
  in everywhere.
- **Connect** — [federation](docs/federation-contract.md) between paired Fogs:
  shared folders, visitors, and error forwarding, plus
  [credentials between sibling apps](docs/connect-contract.md).
- **Operations** — one Inbox for errors, issues, and notices, Sentry-compatible
  [error tracking](clients/flare/README.md), notifications, an activity log,
  checksum-verified self-update, and an [MCP server](internal/mcpserver) so an AI
  assistant can read and manage the box. ⌘K opens the command palette.

## Install

Every install path below fetches Fog's signed release files from
[GitHub releases](https://github.com/fogapp/fog/releases), and installed servers
update from there too. To install from a mirror instead, set `FOG_SOURCE`, the
one value every install path and self-update takes: a repo URL, a directory of
release files, or a `latest.json`. See
[docs/hosting-the-source.md](docs/hosting-the-source.md).

**Bootable USB (recommended).** Flash `fog-installer-x86_64.img` (attached to
every [release](https://github.com/fogapp/fog/releases/latest)) to a USB stick,
boot the machine from it, and follow the wizard, on the attached display or from
any browser at `http://fog.local`. See [docs/installer.md](docs/installer.md), or
[docs/from-repo-to-server.md](docs/from-repo-to-server.md) for the complete
build-flash-boot walkthrough from this repo.

**Proxmox VE host.** Paste this into a node's shell:

```sh
bash -c "$(curl -fsSL https://raw.githubusercontent.com/fogapp/fog/main/proxmox-vm.sh)"
```

It creates a Debian 13 VM with Docker and Fog inside and prints the dashboard URL
— see [docs/proxmox-vm.md](docs/proxmox-vm.md). For a lighter LXC container with
no NAS mounts of its own, use `proxmox-lxc.sh` the same way:
[docs/proxmox-lxc.md](docs/proxmox-lxc.md). Every value is a flag or an
environment variable, so either also runs unattended: add `-- --yes` to the end
of the line to be asked nothing.

**Existing Linux server.**

```sh
curl -fsSL https://raw.githubusercontent.com/fogapp/fog/main/install.sh | sh
```

This installs `/usr/local/bin/fogd` and a systemd unit, creates `/var/lib/fog`,
and starts the first-run wizard on port 8080.

## Development

Requirements: Go 1.26+, Node 22.18+, and Docker for running apps.

```sh
make dev-backend    # run fogd against ./.devdata on :8080
make dev-frontend   # vite dev server on :5173, proxies /api → :8080
make build          # full production build (frontend + static binary)
make test           # go tests
make check          # gofmt, tidy, vet, tests, typecheck, deadcode; releases gate on this
make gen-types      # regenerate TypeScript types from the Go structs
```

| Binary | Purpose |
| --- | --- |
| `fogd` | The server: API, embedded React UI, and everything it manages |
| `fog-setup` | The bootable installer's agent and wizard |
| `fog-console` | Keeps the machine's own display useful |
| `fog-locker` | Reads an offsite locker from any machine, without Fog |
| `fog` | Drives a server from a terminal or a CI job, without the web UI |

The `clients/` directory holds what apps use to integrate:
[fog-client](clients/fog-client/README.md) (Ruby),
[flare](clients/flare/README.md) (error reporting), and
[fogfed](clients/fogfed/README.md) (the consent lens).

## Documentation

**Security:** what Fog protects, how much has been checked, and how to report
a problem — [SECURITY.md](SECURITY.md).

**Running a server**

- [Disaster recovery](docs/disaster-recovery.md)
- [Remote access](docs/remote-access.md) and [away access](docs/vpn.md)
- [When the Internet is down](docs/offline.md)
- [Moving to another network](docs/moving-house.md)
- [Upgrading the shared Postgres](docs/postgres-upgrade.md)
- [Hosting the source elsewhere](docs/hosting-the-source.md)
- [Maintenance](docs/maintenance.md): keeping your own fixes to an app across
  upstream releases
- [Without the web UI](docs/admin-contract.md): the `fog` command, and
  fog-admin/1, the API it speaks
- [Testing the installer on Proxmox](docs/proxmox-testing.md)

**Building an app for Fog** — the contracts an app can implement:

- [fog-backup/2](docs/backup-contract.md): delegated backups
- [fog-signin/1](docs/signin-contract.md): household sign-in
- [fog-files/1](docs/files-contract.md): folders from Files
- [fog-connect/1](docs/connect-contract.md): sibling apps across households
- [fog-integration/1](docs/integrations-contract.md): apps on the same box
- [fog-widgets/1](docs/widgets-contract.md): start page widgets and search
- [fog-shell/1](docs/shell-contract.md): an app's place in Fog's own pages
- [Notifying a person](docs/notify-contract.md): Web Push and ntfy, for apps
- [fog-issues/1](docs/issues-contract.md): an app's own issues, in the Inbox
- [fog-docs/1](docs/docs-contract.md): an app's manual, for people and agents
- [fog-pages/1](docs/pages-contract.md): what a link to an app's page says,
  for another app that was given it
- [fog-catalog/1](docs/catalog-contract.md): publishing apps to the store
- [The event stream](docs/events-contract.md) and
  [the home view](docs/home-view.md)
- [Sealed apps and LAN-only routes](docs/sealed-network.md)
- [The home network and devices](docs/lan-and-devices.md): a place on the
  LAN for discovery protocols, and serial adapters or a GPU for one service

**Protocols and formats**

- [fog-federation/1](docs/federation-contract.md): Fog to Fog
- [fog-locker/1](docs/locker-contract.md): the offsite layout
- [fog-store/1](docs/store-contract.md): the incremental backup store
- [The consent grammar](docs/consent-grammar.md): what a share promises
- [Fog identity](docs/design/fog-identity.md): the visual design spec

Earlier design proposals are in the git history.

## License

Copyright (C) 2026 Matthew Werner

Fog is free software: you can redistribute it and/or modify it under the
terms of the GNU Affero General Public License as published by the Free
Software Foundation, version 3. See [LICENSE](LICENSE) for the full text.

The client libraries under `clients/` (`fog-client`, `flare`, `fogfed`)
are under the MIT License instead, each with its own `LICENSE`,
so an app of any license can build them in to integrate with Fog. The
bundled Plus Jakarta Sans font is under the SIL Open Font License
(`frontend/src/fonts/PlusJakartaSans-OFL.txt`).

The names and logos (Fog, fogapp, Fin, Stream and Glass) are trademarks,
which the licenses don't cover. You may use them to refer to the software,
and run or redistribute it unmodified under them; a modified version you
distribute or offer to others needs its own name. See [TRADEMARKS.md](TRADEMARKS.md).

Issues are welcome; pull requests aren't accepted for now. See
[CONTRIBUTING.md](CONTRIBUTING.md).
