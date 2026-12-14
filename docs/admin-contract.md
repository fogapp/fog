# fog-admin/1 — running fog without its web UI

Everything fog knows about an app is one declarative document, and fog's
web UI is one way to write it. This contract is the other: a small HTTP
surface, `/admin/v1`, that a script, a CI job or the `fog` command drives
with a token. Its central call is **apply**: hand fog an app's manifest and
it makes the app match, writing nothing when nothing changed.

The `fog` command ([below](#the-fog-command)) is the client most people
want. This page is the whole contract it speaks; fog's side of it is
`internal/server/admin_handlers.go`.

Within `fog-admin/1`, changes are additive: fields and calls are added,
never renamed or removed. Fog's own `/api` is not part of it. That API
serves fog's frontend, changes whenever the frontend does, and does not
accept an admin token.

## Tokens

A request carries `Authorization: Bearer <token>`. Tokens are minted:

- in the UI, under **Settings › Command line**;
- on the server's own shell, with `fogd token create --name ci`
  (`--scope read` for a read-only one), which prints the token alone on
  stdout — how a server no browser has opened gets its first;
- by `fog setup --token ci` while setting up a new server.

A token has a name and one of two scopes:

| Scope | May |
|---|---|
| `read` | Every `GET`, and an apply with `?dryRun=1` |
| `write` | Everything here |

A token starts with `fogadm_`, is shown once, and is stored only as a
digest. It opens `/admin/v1` and nothing else: it cannot manage people, read
Files, open a terminal, or mint another token. Everything done with one is
in the activity log as `api:<token name>`. It works from anywhere that can
reach fog, an app's own network included, so a CI runner installed on the
same server can apply to it.

A `write` token is as powerful over the apps as an operator: it can run any
image with whatever access it acknowledges. Keep it like a password, and
give one to an app only if you would let that app run the server.

## Calls

| Call | Does |
|---|---|
| `GET /admin/v1` | The contract, fog's version, the server's name, the token's name and scope, and `docker`: whether anything can deploy |
| `GET /admin/v1/apps` | Every app (`{"apps": [...]}`) |
| `GET /admin/v1/apps/{name}` | One app in full |
| `PUT /admin/v1/apps/{name}` | Apply a manifest. `?dryRun=1` writes nothing |
| `DELETE /admin/v1/apps/{name}` | Delete the app; `?data=1` deletes its data too |
| `GET /admin/v1/apps/{name}/deploy` | The deploy in flight and the last one finished |
| `GET /admin/v1/docker` | Whether Docker runs on the server, and how fog's install of it is going |
| `POST /admin/v1/docker/install` | Install Docker, as the first-run wizard does. Answers at once; `GET` follows it |
| `GET /admin/v1/settings` | The server's settings, a flat map of strings |
| `PUT /admin/v1/settings` | Set the settings named in the body; the rest are left alone |
| `GET /admin/v1/docs` | Every manual: fog's own pages and every app's, each with its pages and what falls short in it ([fog-docs/1](docs-contract.md)) |
| `GET /admin/v1/docs/search?q=…` | The sections of the manuals that match every word, best first; `&source=APP` searches one |
| `GET /admin/v1/docs/{app}/{page}` | One page: its title, summary and markdown, and the commit it was read from. `fog` names fog's own pages |

A refusal is `{"error": "..."}` with a 4xx status: 401 for no usable token,
403 for a read-only token asked to write, 409 for an app that is deploying
or held for review, 400 or 422 for a spec fog won't accept.

### An app

```json
{
  "name": "paperclip",
  "state": "running",
  "desiredState": "running",
  "healthy": true,
  "rev": 7,
  "deployedRev": 7,
  "deploying": false,
  "declared": true,
  "appliedBy": "api:ci",
  "appliedAt": "2026-12-09T10:00:00Z",
  "drifted": false
}
```

`rev` is the newest revision and `deployedRev` the one that last deployed
(0 for an app that never has). `declared` says a manifest has been applied
to the app; `drifted` says applying it again would change something,
because a setting it names was changed on the server since.

One app in full adds `spec` (the app as it stands), `declaredSpec` (the
manifest last applied), `drift` (the changes applying it again would make),
`secretKeys` (names only — a secret's value is never returned) and
`reviewPending`.

### Apply

```json
{
  "manifest": { "name": "paperclip", "spec": { "...": "an AppSpec" } },
  "secrets": { "SESSION_KEY": "..." },
  "acknowledge": { "hostAccess": ["/mnt/tank"] },
  "deploy": true,
  "comment": "bump to 1.4"
}
```

`manifest` is the document fog exports (an app's Config page, or `fog
export`): the app's name and its `spec`, the same `AppSpec` the
[catalog format](catalog-contract.md) describes. Only `manifest.spec` is
required.

Applying to a name no app has creates the app. Otherwise the manifest is
merged three ways, between the app as it stands, the manifest applied last
time, and this one:

1. What this manifest says wins.
2. What it leaves out keeps its current value.
3. What the last manifest named and this one doesn't is removed: an env
   variable, a volume, a route, a start command.

So what fog or an operator added on the server — an integration's
variables, a mount fog wired, where a volume lives in Drive, a hostname —
survives every apply, because no manifest ever named it. The first apply to
an app made in the UI has no earlier manifest to compare with and removes
nothing.

If the result is the app as it already stands and no secret changed,
nothing is written: no revision, no deploy. Applying the same manifest on
every commit is safe.

**Secrets.** A name left out of `secrets` keeps its value; an empty value
deletes it. Fog compares each value with the one it holds and counts only a
difference as a change, so sending the same secrets every time changes
nothing.

**Acknowledgements.** A spec cannot grant itself access to host paths, raw
sockets, LAN addresses or devices; the `acknowledge*` fields of a manifest
are ignored. `acknowledge` in the request grants them, as an operator's
save does in the UI: `hostAccess`, `lanAccess` and `devices` are lists,
`rawSockets` a boolean. Given, it is the whole of what the app is
acknowledged for. Left out, the app keeps what it has. An apply that needs
one it wasn't given is refused, naming it.

**Deploying.** With `deploy`, a deploy starts when the apply changed
something or when the app's newest revision has never deployed. It runs
after the answer; follow it at `/deploy`.

The answer:

```json
{
  "name": "paperclip",
  "created": false,
  "changed": true,
  "changes": [
    { "section": "source", "what": "changed" },
    { "section": "env", "item": "OLD_FLAG", "what": "removed" },
    { "section": "env", "item": "GLASS_URL", "what": "kept" }
  ],
  "secretsChanged": [],
  "rev": 8,
  "deploying": true
}
```

`what` is `added`, `changed`, `removed`, or `kept` (something the app has
that the manifest doesn't name, left as it is). A dry run answers the same,
with `dryRun: true` and, when fog would refuse the result, `problem`.

An app built from a git repository that has never deployed answers
`"waiting": "deployKey"` with `deployPublicKey`: give that key read access
on the git host, and the deploy succeeds; apply again if it had already
failed.

### A deploy

```json
{
  "current": { "running": false },
  "last": { "rev": 8, "status": "succeeded", "finishedAt": "2026-12-09T10:02:11Z", "logTail": "..." }
}
```

`current.running` is true while a deploy is in flight, with its `stage`.
`last.status` is `succeeded` or `failed`; a failed one carries
`diagnosis` (`title`, `fix`) when fog recognises the failure.

### Docker

`GET /admin/v1/docker` answers `available`, and `install`: `supported`
(fog installs Docker on Linux only), `running`, `done`, `error` when it
failed, and `lines`, the install's output so far. `POST
/admin/v1/docker/install` starts fog's own install, the one the first-run
wizard offers (Docker's convenience script), and is refused when Docker
already runs or an install is under way.

### Settings

`GET` answers every setting as a string. A setting fog won't show (the
recovery kit passphrase) answers `""` beside `<name>_set`, which is `"on"`
when it has a value. `PUT` takes a map of the settings to change and
refuses an unknown name or an invalid value without changing any.

## The `fog` command

`fog` is one binary with nothing to install beside it. Every
[release](https://github.com/fogapp/fog/releases/latest) from v0.15.15
carries it as `fog-linux-amd64`, `fog-linux-arm64`, `fog-darwin-arm64` and
`fog-darwin-amd64`, each named with its sha256 in the release's signed
`latest.json` and in `SHA256SUMS`:

```sh
curl -fsSL -o fog https://github.com/fogapp/fog/releases/latest/download/fog-linux-amd64
chmod +x fog && sudo mv fog /usr/local/bin/
```

From a checkout, `make backend` builds `bin/fog`. Any `fog` works with any
server that speaks `fog-admin/1`.

It reads where the server is and its token from the environment:

```sh
export FOG_URL=https://fog.home.example
export FOG_TOKEN=fogadm_…
```

| Command | Does |
|---|---|
| `fog status` | The server, its apps, and what is undeployed or has drifted |
| `fog export [-o DIR] [APP…]` | Write the server's apps and settings as files |
| `fog diff [-f DIR]` | What `apply` would change. Exits 2 when there is anything, 1 on a refusal |
| `fog apply [-f DIR]` | Make the server match the files |
| `fog delete [--data] APP` | Delete one app |
| `fog setup` | First-run setup of a new server |
| `fog docker [install]` | Whether the server has Docker; `install` has fog install it and follows the install to its end |
| `fog docs [APP [PAGE[#PART]]]` | The manuals: every one, an app's pages, a page as markdown, or one part of it. `-q WORDS [APP]` searches them |
| `fog explain APP/CODE` | What an app's error code means, and where the fix is, given a code or an issue's id |
| `fog docs-check [-min LEVEL] [DIR]` | Grade the manual in an app's repo, as fog does, with no server; fails under `-min` (bronze by default). For the app's CI |

A directory is what `export` writes:

```
my-server/
  settings.yaml          the settings that have a value
  apps/
    paperclip.fog.yaml   one manifest per app, named for the app
```

Secrets are never in it. `apply` reads the value of each secret a manifest
names from `--secrets-file` (lines of `APP.NAME=value`) or from
`FOG_SECRET_<APP>_<NAME>` in the environment (`FOG_SECRET_PAPERCLIP_SESSION_KEY`;
dashes in the app's name become underscores). One with no value anywhere
is not sent, and keeps the value the server has.

`apply` takes:

- `--wait` — wait for every deploy it started, and fail if one fails;
- `--no-deploy` — save the changes without deploying them;
- `--acknowledge` — grant what the manifests acknowledge. Without it, an
  app that needs a host path is refused: the flag is you saying you read
  the manifests;
- `--prune` — delete apps that were applied before and have no manifest
  now. An app made in the UI was never applied, and is never pruned. Data
  is never deleted;
- `--secrets-file FILE`, and `--timeout` for `--wait`.

### From nothing to a running server

```sh
export FOG_URL=http://fog.local:8080
FOG_ADMIN_PASSWORD=… fog setup --username admin --token ci > token
export FOG_TOKEN=$(cat token)
fog docker install           # a server that has Docker already says so
fog apply -f my-server --wait
```

`fog setup` is the one command that uses fog's own API rather than this
contract, since no token exists yet: it creates the operator's account, as
the wizard does, mints the token as that operator, and signs out.

### Adopting a server that already runs

```sh
fog export -o my-server      # write what the server has
fog diff -f my-server        # prints "unchanged" for every app
git -C my-server init
```

From then on, edit the files and `fog apply`.

## Beside the UI

An app a manifest has been applied to says so on its Config page. Editing
it there still works; the next apply puts every setting the manifest names
back to what the manifest says, and `fog status` reports the app as
drifted in the meantime.
