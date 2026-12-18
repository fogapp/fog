# fog-catalog/1 — publishing apps to fog's store

Fog's app store isn't built into fog. It is built from **catalogs**: git
repositories, each a list of apps and everything fog needs to install them
with one click. A fog reads the catalogs in its list (Add app › App store ›
the cog › Catalogs), first to last, and its store is everything they hold.

Out of the box the list is fog's own two:

| Catalog | What's in it |
|---|---|
| `fog-apps` | The apps built for fog that are published for anyone to run — Fin, for now |
| `fog-catalog` | Well-behaved self-hosted apps packaged for fog — the arr stack, media servers, Immich, Paperless, Gitea… |

Anyone can publish another, public or private: a household's own apps
that aren't published can live in a private catalog that only its fog
reads. Put the layout below in a repository, and anyone
who adds its URL to their list gets your apps in their store. This page is
the whole format; fog's reader is `internal/catalog` (`format.go`), and its
rules are the ones written here.

## Layout

```
catalog.yaml              the catalog itself
apps/<id>/app.yaml        one app
apps/<id>/<artwork>       the logo and screenshots app.yaml names
packs.yaml                the uses setup offers, if the catalog has any
```

Anything else in the repository (a README, CI) is ignored.

## `catalog.yaml`

```yaml
format: fog-catalog/1
name: my-apps
title: My apps
description: Apps I've packaged for fog.
featured: [paperclip]         # shown in a fog's store until its operator chooses
order: [paperclip, notebook]  # display order within a category
```

- `format` is required and must be `fog-catalog/1`; fog refuses a catalog
  in a format it doesn't read.
- `name` is informational. A fog knows a catalog by the name it is given in
  that fog's list.
- `featured` and `order` may name only apps in this catalog. Apps that
  `order` doesn't name come after the ones it does, by title.

## `apps/<id>/app.yaml`

One app: what it is, how it runs, and what to ask at install. The folder
name is the app's `id`, which must match the `id` field. It is also the
app's default name on a fog, so it follows app-name rules: lowercase
letters, digits and dashes.

```yaml
id: paperclip
title: Paperclip
description: A one-line summary for the store's cards.
category: Utilities
icon: '📎'                 # shown wherever there's no logo
spec:                      # an AppSpec — exactly what fog's API takes
  source:
    type: image
    image: ghcr.io/someone/paperclip:1
  env:
    TZ: Etc/UTC
    BASE_URL: https://{{fqdn}}
  secrets: [SESSION_KEY]
  volumes:
    - name: data
      mount: /data
  routes:
    - port: 8080
  health:
    path: /healthz
  backup:
    enabled: true
options:                   # asked at install
  - key: SESSION_KEY
    label: Session key
    target: secret:SESSION_KEY
    required: true
    generate: hex64
  - key: tz
    label: Timezone
    target: env:TZ
    default: Etc/UTC
companions:                # "also install" checkboxes
  - id: gotenberg
    blurb: Renders documents to PDF for Paperclip's exports.
requires:
  cpu: x86-64-v2           # amd64 hosts below this are told why it won't run
  fog: v0.15.0             # the oldest fog release it works on; an older one is told to update first
footprint:                 # what the app costs the machine; bytes
  memory: 209715200
  memoryPeak: 524288000
  cpu: light               # light | moderate | heavy
  disk: 314572800
  diskGrows: the documents you add
projectUrl: https://github.com/someone/paperclip
about: |
  Two or three short paragraphs: what the app is for, and what it is
  like to live with.
highlights:
  - Three to six short feature lines
  - Each a fragment that starts with the capability
  - Shown as a list on the app's page
logo: logo.svg
screenshots:
  - src: shot-1.webp
    alt: The library, sorted by date added
developer: Someone
license: MIT
website: https://paperclip.example
docs: https://paperclip.example/docs
```

Fields are read strictly: a key fog doesn't know (a misspelling) is an
error, not something silently ignored.

### `spec`

The same `AppSpec` fog uses everywhere. Installing from the store and
creating the app by hand produce identical apps, and everything stays
editable afterwards. `{{fqdn}}` and `{{commit}}` are filled in at deploy.
The parts most catalogs use:

- **`volumes`** with no `files` are the app's own data. Fog places them under
  `Apps/<App>/<volume>` in Drive and backs them up. A volume that reads the
  household's media names a library: `files: Content` or
  `files: Content/<Library>` (Movies, Music…). Any other folder is refused.
  Give every volume a **`class`** — `state`, `blobs`, `library` or `cache`
  ([volume classes](files-contract.md#volume-classes)): a volume of
  attachments or archives is `blobs`, so a household can keep it on a NAS,
  and one the app can rebuild is `cache`, so nothing backs it up. Name the
  narrowest library a volume needs (`Content/Movies`, not `Content`).
  Since fog v0.15.32.
- **`routes`**: at least one. The store installs apps people open.
- **`aux`** sidecars for a database or broker the app brings with it, or
  **`needs.postgres`** for a database in fog's shared Postgres. Sidecars
  sit on a private network of the app's own, so they can't reach fog's
  shared Postgres; an app whose database is used from a sidecar brings
  its own. A sidecar that must read another's files (an API and its
  worker, both reading uploads) lists them under **`mounts`**:
  `{volume: <a volume declared elsewhere in the spec>, mount: <path>}`.
  The volume stays one volume, backed up once, and a volume declared
  read-only is read-only wherever it is mounted. Since fog v0.15.3.
- **`files`** with `content`: small config files or init hooks, written
  into the container.
- **`folder`**: where the app is filed in the sidebar and on Home. Leave
  it out for an app people open; an app that keeps a fog going rather than
  being used for its own sake (a broker, a model server, a metrics store)
  says `folder: Infrastructure`. Any short name is a folder, and the
  operator may change it at install. It is where the app starts: each
  person can move it, and rename, reorder or hide the folder, in their own
  sidebar. Since fog v0.15.23.
- **`dependencies`**: the apps this one runs on top of and that nobody
  opens for their own sake, by id: `dependencies: [sabnzbd]`. While this
  app is installed, each one named that is also installed is left out of
  the sidebar and Home and listed on this app's page instead, unless a
  person adds it to their own sidebar; search still finds it. It only moves where an app is listed: what this app may read
  or reach is still `uses`, and offering to install one is still
  `companions`. An app nothing depends on any more is listed again. Since
  fog v0.15.23.
- **`requires`**: the apps this one cannot work without, by id:
  `requires: [searxng]`. It is a hard dependency, and fog holds to it:
  - fog refuses to install the app while one it requires is missing, and
    says which. The store installs each one first, so every app named
    here must also be one of the entry's `companions`; it is shown ticked
    and can't be unticked.
  - the app is connected to each one from its first deploy, with nothing
    for the operator to press: fog adds it to `uses` and `reach`, so the
    two are wired on the network and `GET /app/v1/connections` says where
    it is ([events contract](events-contract.md)). It can't be
    disconnected while it is required.
  - a required app that is already installed is prepared: if it has no
    `connection` and its own catalog entry declares one (it was installed
    before the entry did), fog gives it that `connection` as a revision of
    its own, when the app that requires it is installed, confirmed after
    review, or saved. Only the `connection`: anything else the entry has
    come to say is the operator's to bring in under Config › Manifest.
    Nothing is deployed, since a connection is read from the newest spec.
    The install pane says so beside the app: "already installed · will be
    prepared for …" (`prepares` on the entry in `GET /api/catalog`).
  - fog refuses to delete a required app while an app that requires it is
    installed, and says to delete that one first.
  - a required app that is stopped, not running or no longer installed is
    a critical issue on the app that requires it.

  This is not the entry's own top-level `requires`, which is about the
  machine (`cpu`, `fog`). An app that only works better with another uses
  a [want](integrations-contract.md#wants), which the operator connects.

### `options`

What the install pane asks. `target` says what an answer fills:

| target | fills |
|---|---|
| `env:<KEY>` | an environment variable |
| `secret:<KEY>` | a secret in fog's vault. `<KEY>` must be in `spec.secrets` |
| `volume:<name>` | where that volume lives. The spec's placement is the default |
| `repo` | the git clone URL, for a `git` source |

`default` prefills an answer. `generate` (`alnum32`, `hex32`, `hex64`,
`hex128`) mints a fresh random one. An option with either is tucked under
Advanced, and so is one marked `advanced: true`. Aim for an install that
asks nothing.

### `companions`

Other apps offered alongside this one. A companion may be in any catalog the
fog reads. It is offered only when every one of its options can be answered
without asking (a default, a generator, or the timezone), or is `advanced`
and not `required`, so it may stay blank. Otherwise fog drops it from the
offer and reports why.

A companion the spec also names in `requires` is not a choice: the store
installs it before the app.

### Artwork

`logo` and each screenshot's `src` are file names in the app's own folder.
They must be svg, webp, png or jpeg, at most 8 MB each. Fog serves them
from its own copy of the catalog, so a fog with no route to the internet
still shows them. A logo is drawn inside a rounded tile, unless its file
is named `tile.<ext>`, which is drawn edge to edge. Every screenshot needs
`alt` text: it is the caption, and what a screen reader says.

### Building from source

An app fog builds from git sets `spec.source.type: git` with its `repo`,
`branch` and `dockerfile`. Give a public repository's `https://` clone
URL: any fog can clone it with no key. A private repository needs its SSH
URL, plus each installing fog's deploy key added to it, so it suits a
private catalog rather than a published one.

fog's own catalogs also use `firstParty: <repo>` for apps whose repository
a fog's operator may host themselves. The clone URL then comes from that
fog's settings (Add app › App store › the cog › First-party app source),
and the entry's `publicRepo` (e.g. Fin's `https://github.com/fogapp/fin.git`) is
the fallback when there is none.

## `packs.yaml`

Setup asks how a person will use fog, and installs the apps
for each answer. Each answer is a pack:

```yaml
packs:
  - id: video
    title: Watch videos              # an answer to the question
    blurb: Download and watch TV, movies and YouTube.
    apps: [stream, hook]
  - id: developer
    title: Install developer tools
    blurb: Monitoring, Git hosting and builds.
    apps: [glass, gitea, devop]
    extra: true                      # offered apart, after the uses
  - id: ai
    title: Enable AI
    blurb: Lets apps summarize, sort and answer.
    apps: [think]
    keyApps: [net, chat]             # can use a provider's key through it
    extra: true

firstSteps:                          # what is left for a person, by app
  sabnzbd: Add your news server

needsDomain: [fin, chat]             # nobody can sign in to these without a domain
```

- `apps` names only what the pack is about, from any catalog the fog reads.
  Each app's `default: true` companions come with it, installed first, so
  Hook brings SABnzbd without the pack saying so.
- Choosing several packs installs every app in them once.
- Connections aren't listed either. Each app declares the apps it
  [wants](integrations-contract.md#wants), and that is what there is to
  connect among the ones installed.
- A pack is offered whole or not at all. Each of its apps must install
  without asking anything, as a companion must; a pack that names one that
  can't, or that no catalog has, is left out and reported in the app store's
  settings. One with an app this fog has no source for is left out too, and
  one this machine can't run is shown with the reason.
- If two catalogs have a pack with the same id, the one higher in the list
  wins.
- `keyApps`, on the pack that enables AI, names the apps that can ask an
  outside provider's models through the pack's app. Setup shows which of them
  were chosen beside the field for the provider's key, and has those allowed
  to use it. Leave out an app that promises never to ask a model outside the
  house. The pack's app takes the key in an option called
  `ANTHROPIC_API_KEY` or `OPENROUTER_API_KEY`, and the apps allowed it in one
  called `THINK_SERVER_FRONTIER_APPS`.
- `firstSteps` says, in a few words that start with a verb, what a person has
  to do in an app once it is running. Setup's last screen lists them. An app
  that needs nothing isn't in it.
- `needsDomain` names the apps, from any catalog, that nobody could sign in to
  on a fog without a domain: those with no sign-in but fog's, and those whose own
  passkeys need an https address. The store and setup say so and don't install
  them until there is one. An older fog refuses a `packs.yaml` with this key, and
  does without the packs.

It is a file of its own because a fog older than packs ignores a file it
doesn't know, and would refuse a `catalog.yaml` with a key it doesn't.

## How a fog reads a catalog

- **Fetching.** A fog clones each catalog into its data directory, then
  fetches every six hours, when its list changes, and on **Fetch now**. A
  public catalog clones over `https://`. A private one clones over SSH with
  the fog's catalog key, shown on the settings page for you to add as a
  read-only deploy key. A path on the fog's own disk works too.
- **One app at a time.** An app that doesn't validate is left out, and the
  settings page lists it with the reason. The rest of the catalog still
  loads. Only an unreadable `catalog.yaml` drops the whole catalog.
- **Ids are first come, first served.** If two catalogs in a fog's list
  have the same id, the app comes from the one higher in the list, and
  the other is reported as shadowed.
- **Trust.** Apps from fog's own catalogs install directly. Apps from any
  other catalog are created **held for review**: the operator reads what
  the app will run (its image, folders, ports, host access) and approves
  it before anything deploys. Nothing in a catalog can make its own apps
  trusted.
- **Certified.** An app that builds from its own fog repository
  (`firstParty`) is one built to run on top of fog, and the store marks it
  with a checkmark, lists it under **Certified**, and features it. Fog
  works this out itself: an `app.yaml` that sets `certified` is refused.
- **Offline.** A fog release carries a copy of fog's own catalogs, read
  until the first fetch succeeds.

## Checking a catalog

Point a fog at it (a path on its disk is fine while you work) and open
the app store's settings (Add app › App store › the cog): every problem is
listed by app. fog's own catalogs are checked by fog's tests. With
checkouts beside fog's (or under `$FOG_CATALOGS`), `go test -count=1
./internal/catalog` loads both and fails on any problem. It fetches each
checkout and reads its origin's default branch, so they needn't be pulled;
a file you have changed is read from your checkout, so an entry can be
checked before it is pushed. `-count=1` matters: Go doesn't see changes
outside fog's own repository, and would repeat an earlier result.

## Versioning

`fog-catalog/1` is frozen by this page. New optional fields may be added
to `app.yaml` as fog grows: a fog that doesn't know a field refuses the
entries that use it and loads the rest. Anything that changes how a
reader must behave gets a new format.
