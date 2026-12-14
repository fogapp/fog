# Headless — fog from a repo, without the UI

*Proposal, 2026-12-09. Status: accepted 2026-12-09 with the decisions in
§7; steps 1 to 3 built the same day, not yet released. §9 says what was
built differently from the text and what is still to come. The contract as
it stands is [admin-contract.md](admin-contract.md).*

Fog answers "how do I run my home server?" with a web UI. Some people will
not consider a server they cannot describe in a git repository and apply
from a terminal. This proposal makes fog fully drivable without a browser,
in three steps: a credential a script can hold, a small versioned
declarative API, and a `fog` command line over it.

**The one-sentence design:** fog gains admin tokens that open one new
surface, `/admin/v1` (`fog-admin/1`), whose central call is an idempotent
*apply this manifest* built on the manifest merge fog already has; a `fog`
CLI with `diff` and `apply` drives it from a directory of the same
`<name>.fog.yaml` files fog already exports.

A Terraform provider is deliberately not in this plan. It becomes a thin
wrapper over `fog-admin/1` once that exists, and is worth building when
people ask for it.

---

## 1. What is already there

The plan is small because most of the machinery exists.

| Already in fog | Where | What it gives this plan |
|---|---|---|
| One declarative app object | `AppSpec`, `internal/apps/spec.go:27` | The thing to declare |
| A manifest format, exported and imported | `apps.Manifest`, `<name>.fog.yaml`; `GET /api/apps/{name}/export`, `POST /api/apps/import` | The file format, unchanged |
| A merge that lays a manifest over a live spec and keeps what fog or the operator added | `apps.MergeManifest`, `internal/apps/manifest_merge.go` | The core of *apply* |
| A dry run of that merge, returning the changes | `POST /api/apps/{name}/manifest` | The core of *diff* |
| A record of what an app was made from | `store.AppOrigin` (`internal/store/origins.go`) | The "last applied" declaration |
| Named, revocable, digest-stored bearer tokens | MCP tokens, `internal/server/mcp_handlers.go` | The token model to copy |
| A surface outside `/api`, free of session auth and the Origin guard | `/mcp`, `/app/v1` | The mounting pattern for `/admin/v1` |
| First-run setup in one unauthenticated request | `POST /api/setup`, `internal/server/handlers.go:192` | Headless install, already possible |
| Validated settings as a flat map | `editableSettings`, `GET/PUT /api/settings` | Declarative settings, nearly free |

What is missing:

1. No credential a script can hold. `/api` takes a person's session; a
   bearer session is pinned to the address it signed in from, and MCP
   tokens open only `/mcp`.
2. No stable contract. The ~285 admin endpoints under `/api` serve fog's own
   frontend and change whenever it does.
3. `MergeManifest` never removes anything, by design. A declarative apply
   must remove what the declaration used to name and no longer does.
4. An origin is written once, at creation (`SetAppOrigin` is `ON CONFLICT DO
   NOTHING`). Apply needs it updated every time.
5. Catalog install options are resolved in the frontend; the server is
   handed a finished spec. A headless install from the store needs that on
   the server.

---

## 2. Principles

- **Fog stays the system of record.** The repo is an input, as the UI is.
  Every apply is a revision with an actor, exactly like a save in the UI.
- **The private API stays private.** Tokens do not open `/api`. They open
  only `/admin/v1`, so the contract is the allow-list, and the frontend's
  endpoints remain free to change.
- **Fog's own additions are not drift.** Wiring, integration secrets,
  volume placement and approvals that fog or the operator added survive an
  apply, because the declaration never named them.
- **A token is not a person.** It cannot mint tokens, manage people, open a
  terminal or read Files. Those stay behind a browser session.
- **Nothing the UI refuses is allowed headless.** Preflight, spec checks and
  acknowledgements all apply; they are answered explicitly, never skipped.

---

## 3. Step 1 — Admin tokens

### Model

A new `admin_tokens` table mirroring `mcp_tokens`: name, digest, created,
last used, and one right:

| Scope | May |
|---|---|
| `read` | Every `GET` on `/admin/v1`, including dry-run apply. For `fog diff` in CI. |
| `write` | Everything on `/admin/v1`. |

Tokens carry a recognisable prefix (`fogadm_…`) so a leaked one is
greppable and can never be mistaken for a session.

### Gate

`adminTokenAuthed`, shaped like `mcpAuthed`:

- rate limited per source address before any digest work (`limitStranger`);
- lookup by digest, never a plaintext compare;
- refused from an app container's network, as sessions are — a token an app
  got hold of is no one;
- the token's name rides the context, and every change is audited as
  `api:<name>`.

Handlers shared with `/api` read their actor from `s.actor(r)`, which today
assumes a person. That becomes an actor on the context that either gate
sets. This is the one refactor in step 1 and should land first, on its own.

### Minting

- **Settings › Tokens**, beside the MCP tokens: name, scope, shown once.
  Only a browser session may mint or revoke.
- **On the box:** `fogd token create --name ci --scope write`, a new case in
  fogd's existing `command` switch (`cmd/fogd/main.go`). Root on the box
  already owns everything, and this is what makes a server with no browser
  ever attached possible.
- **Unattended installs:** `install.sh` and `proxmox-vm.sh` already take
  `FOG_ADMIN_USER` and `FOG_ADMIN_PASSWORD`. Add `FOG_ADMIN_TOKEN_FILE`: a
  path the installer writes a freshly minted token to.

### Done when

A token made in Settings or on the shell authenticates `GET /admin/v1`,
appears in the audit log under its own name, stops working the moment it is
revoked, and is refused on every `/api` route.

---

## 4. Step 2 — `fog-admin/1`

Documented in `docs/admin-contract.md`, in the manner of the other
contracts. Within `/1`, changes are additive only.

### Surface

| Call | Does |
|---|---|
| `GET /admin/v1` | Fog version, contract version, the token's name and scope |
| `GET /admin/v1/apps` | Every app: name, status, whether it is declared, whether it has drifted |
| `GET /admin/v1/apps/{name}` | The live spec, the last applied manifest, drift, deploy state, secret names |
| `PUT /admin/v1/apps/{name}` | **Apply.** Creates or updates. `?dryRun=1` changes nothing and answers the same body |
| `DELETE /admin/v1/apps/{name}` | Delete; `?data=1` as today |
| `GET /admin/v1/apps/{name}/deploy` | The current or last deploy: stage, status, log tail, diagnosis |
| `GET` / `PUT /admin/v1/settings` | The editable settings map. `PUT` sets only the keys it names |

That is the whole of v1. NAS shares and offsite targets are already
name-keyed `PUT`s under `/api` and follow as the same shape in a later
minor addition. The domain flow (check, verify, apply) is multi-step and
stays in the UI for now.

### Apply

Request:

```yaml
manifest:            # the same document fog exports
  name: paperclip
  spec: { ... }
secrets:             # values; a name left out keeps its value
  SESSION_KEY: "..."
acknowledge: [hostAccess:/mnt/tank]   # see below
deploy: true
comment: "bump to 1.4"
```

Semantics, a three-way merge in the manner of `kubectl apply`:

1. **previous** is the app's last applied manifest (its origin), **next** is
   the one in the request, **live** is the current spec.
2. `MergeManifest(live, next)` as today: what the manifest says wins, what
   it leaves out keeps its live value.
3. New: anything **previous** named and **next** does not is removed — an
   env var, a volume, a route, a process. What fog or the operator added is
   in neither, so it stays.
4. If the result equals **live** and no secret changed, nothing is written:
   no revision, no deploy, `changed: false`. This is what makes apply safe
   to run on every commit.
5. Otherwise one revision is saved, the origin is replaced with **next**
   (kind `applied`, with the token's name), and a deploy starts if asked.

The answer is the list of `ManifestChange` lines fog already produces,
extended with `removed`, plus `changed`, the new revision and whether a
deploy began. A dry run answers the same without step 5.

Work this needs in `internal/apps`: a `previous` argument to the merge and
the `removed` change; in `internal/store`: an upsert for origins.

### The awkward cases

- **Secrets are write-only.** The server compares a submitted value with
  the stored one and reports `changed` or not, so an unchanged secret is a
  no-op without ever being read back. A `write` token can therefore test a
  guess at a secret; it can already overwrite it, so nothing is lost.
- **Acknowledgements.** Host access, raw sockets, LAN access and devices
  are "never the manifest's: only the operator's save makes one". Apply
  keeps that rule: the manifest cannot grant them. The request's
  `acknowledge` list does, item by item, and an apply that needs one it was
  not given fails naming exactly what to add.
- **Review holds.** An apply is the operator's own act, so it creates the
  app approved, as an install from the UI does. Dry run is the review.
- **Git apps.** The first deploy needs the deploy key on the git host. Apply
  answers `waiting: deployKey` with the public key, and the deploy call
  reports the same until a deploy succeeds.
- **Deploys are asynchronous.** Apply returns once the revision is saved.
  Callers poll `/deploy`; the CLI's `--wait` does it for them.
- **Installs from the store.** A manifest may give `from: {catalog, entry,
  options}` in place of `spec`. The server resolves the entry and its
  options into a spec, which means moving option resolution out of the
  frontend and into `internal/catalog`. This is the largest single piece of
  step 2 and can ship after the rest.

### In the UI

An app whose origin is `applied` shows "Managed from outside by
`api:<token>`" on its Config page. Saving there is allowed, with a warning
that the next apply reverts any field the declaration names. Drift is the
existing origin comparison (`origin_handlers.go`), restricted to those
fields.

### Done when

Applying an exported manifest to the server it came from reports
`changed: false`. Removing an env var from the file and applying removes it
and nothing else. An app wired to a provider keeps its wiring across both.

---

## 5. Step 3 — the `fog` CLI

`cmd/fog`: one static Go binary, built for linux/amd64 and darwin/arm64 and
attached to releases the way `fog-locker` is. It speaks only `/admin/v1`
and shares the manifest types with fogd, so it needs no generated client.

### Configuration

`FOG_URL` and `FOG_TOKEN`, or `--url` and `--token-file`. Nothing else in
v1.

### The repository it reads

```
my-server/
  settings.yaml          the settings map
  apps/
    paperclip.fog.yaml   exactly what "Export" writes
    jellyfin.fog.yaml
  secrets.env            PAPERCLIP.SESSION_KEY=...   (not committed)
```

Secrets come from `--secrets-file` or from the environment
(`FOG_SECRET_PAPERCLIP_SESSION_KEY`), so sops, age or a CI secret store all
work without fog knowing about them.

### Commands

| Command | Does |
|---|---|
| `fog status` | Server version, apps, anything deploying or drifted |
| `fog export [--all] -o dir` | Write manifests and settings from a running server: the way in for an existing fog |
| `fog diff -f dir` | Dry-run apply of everything; prints the changes; exits 2 when there are any |
| `fog apply -f dir [--wait] [--prune] [--acknowledge ...]` | Apply, optionally waiting for every deploy and failing if one fails |
| `fog delete <app> [--data]` | Delete one app |
| `fog setup` | First-run setup of a fresh server, over `POST /api/setup` |

`--prune` deletes apps the directory no longer holds, and only apps whose
origin is `applied`. An app made in the UI is never pruned, and data is
never deleted without `--data`.

### Done when

`fog export` on a running server followed by `fog diff` prints nothing, and
a fresh VM goes from `proxmox-vm.sh` to a server running the same apps with
`fog setup` and `fog apply --wait`, without a browser being opened. That
second check belongs in CI as a live test.

---

## 6. Order of work

| # | Piece | Size | Depends on |
|---|---|---|---|
| 1 | Actor on the context instead of person-only | Small | — |
| 2 | `admin_tokens`, the gate, Settings page, `fogd token` | Medium | 1 |
| 3 | Three-way merge with removal; origin upsert | Medium | — |
| 4 | `/admin/v1` apps: get, apply, dry run, delete, deploy | Medium | 2, 3 |
| 5 | `/admin/v1/settings`; `docs/admin-contract.md` | Small | 2 |
| 6 | `fog` CLI: status, export, diff, apply, delete, setup | Medium | 4, 5 |
| 7 | "Managed from outside" in the UI; drift | Small | 4 |
| 8 | Live end-to-end test: fresh VM to running apps | Small | 6 |
| — | Installs from the store by entry and options | Medium | 4; after the first release |

Pieces 1 and 3 touch no public surface and can land ahead of everything
else. After 6, "can you run fog headless?" has a yes; 7 and 8 make it one
worth advertising.

---

## 7. Decisions

Decided 2026-12-09:

1. **Tokens open only `/admin/v1`,** never `/api`. The frontend's endpoints
   stay free to change.
2. **A UI edit to a managed app warns; it does not lock.** A lock comes
   later, with an install-time flag that turns UI access off altogether
   (§8): on a server set up that way there is no one to warn.
3. **An apply can grant acknowledgements,** through the explicit
   `acknowledge` list in the request, never through the manifest.
4. **Store-by-entry (piece 8) is not in the first release.** It ships with
   full specs; `fog export` already turns an installed catalog app into a
   manifest.

5. **The CLI is called `fog`.**
6. **README principle 1 reads "Web UI first"**, not "Everything through the
   UI": fog remains the system of record, and the UI is the first of its
   clients rather than the only one.

## 8. Not in this plan

- A Terraform or OpenTofu provider.
- A flag at install that disables UI access. On such a server managed apps
  are locked rather than warned about, and the admin pages are not served.
  It needs its own answer for what stays reachable (sign-in for the
  household's apps, the recovery paths) before it is built.
- People, passkeys, invitations, pairing with another household.
- The domain and remote-access flows, NAS shares, offsite targets.
- Files, the web terminal, logs, backups and restores.
- An OpenAPI document. The contract page and the shared Go types are enough
  until a second client exists.

## 9. As built

What differs from the text above:

- **The last applied manifest has its own table** (`app_declarations`), and
  the origin is left alone. An origin is a fact about how an app was made,
  which the Config page compares with its catalog entry; overwriting it on
  every apply would have cost a catalog app that comparison.
- **Step 1 needed no refactor.** `Server.actor` reads the admin token from
  the request's context when there is no person, and the handlers shared
  with `/api` (delete, deploy status, settings) work unchanged.
- **Acknowledgements on the command line** are `fog apply --acknowledge`,
  which states what the manifests themselves acknowledge. A list typed per
  app would not fit a directory of apps; the flag is still the operator's
  explicit yes, and fog still ignores a manifest's own.
- **`fog setup --token NAME`** mints the first token remotely, as the
  operator it has just created. It replaces `FOG_ADMIN_TOKEN_FILE` in the
  installers, which is not built.
- **A token's failures are rate limited, not its successes**: an apply
  across many apps with `--wait` would otherwise meet the limiter.
- **A token works from an app's network**, where a session never does, so
  a CI runner installed on the same fog can apply to it.
- **Docker is on `/admin/v1`** (`fog docker install`). The first run
  against a fresh VM found that a new server has none and only the wizard
  could install it.
- **The live test (piece 8) was run by hand on 2026-12-10**, on a fresh
  Ubuntu 24.04 VM: install, `fog setup --token`, `fog docker install`,
  `fog apply --wait` to a running app, a changed env and secret, a failed
  deploy, a removed line, `--prune`, and an export that diffs clean. It is
  not automated.
- **The UI page is Settings › Command line**, on its own beside AI
  assistants.

Still to come:

- `fog status` says "never deployed" of an app whose only deploy failed;
  it should say the deploy failed.
- Installs from the store by entry and options.
- NAS shares, offsite targets and the domain flow on `/admin/v1`.
