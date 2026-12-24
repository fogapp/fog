# fog-integration/1 — connecting one app to another

An app that offers something to the other apps on the box (Glass takes
their telemetry) declares the offer. An app that can use another declares
that it wants it. Its **Integrations** tab lists one entry per app it
wants, and connecting one is a single click: fog asks the provider to mint
a credential for that app alone, writes it into the app's environment,
grants it any access to the app it asked for, and redeploys it. Nobody
copies a key, and the tab never shows which variables are set.

This sits beside [connections](events-contract.md#connections-get-appv1connections),
which hand every consumer the provider's one shared secret at runtime.
An integration is for a provider that can mint per-app credentials and a
consumer that reads plain environment variables: each consumer's
credential can be revoked on its own, and the consumer needs no fog
client.

## Declaring

A git app declares its offers and wants in its repo's `fog.yaml`, beside
`signin` and `gettingStarted`. Fog reads that file at every deploy and
records the `integrations` block, so a push reaches the installed app.
The catalog and an imported manifest only seed an app's spec at install,
and are never re-read.

```yaml
# glass's fog.yaml
integrations:
  offers:
    - id: monitoring
      title: Monitoring
      blurb: Requests, errors, logs and profiles from this app show up in Glass, …
      env:
        GLASS_URL: "{{url}}"
        GLASS_PUBLIC_URL: "{{public_url}}"
      secrets: [GLASS_API_KEY, GLASS_READ_TOKEN]
      capabilities:
        - Requests, errors, logs and profiles show up in Glass
        - Read Glass's charts, monitors, incidents and deploys

# newtab's fog.yaml
integrations:
  wants:
    - offer: glass/monitoring
      as: { GLASS_READ_TOKEN: NEWTAB_GLASS_TOKEN }

# hook's fog.yaml
integrations:
  wants:
    - app: sabnzbd
      capabilities: [Sends downloads to SABnzbd]
    - app: stream
    - offer: stream/library
```

Make one offer per thing an operator would connect, not one per
credential. Connecting an app to Glass is one choice, so Glass's single
offer mints both the ingest key the app reports with and the read-only
token its widgets read with; an app that only reports leaves the token
unread.

A block fog can't read, such as a misspelt field or an offer with no
title, is left out of that deploy, with a warning in its log.

An image app has no repo, so the same blocks go in its spec:
`connection.offers` and `wants`. A spec can also override a git app's
declaration, because the spec is the operator's. An offer or want in the
spec wins over the repo's under the same name, and so does
`connection.port`. Without a connection in the spec, `integrations.port`
or else the app's health port is where `{{url}}` points.

### Offers

- `id` names the offer in calls to the provider; lowercase, like an app
  name.
- `env` is set in the consumer's spec as written. `{{url}}` is the
  provider's address: `http://<app>[:<port>]<path>`, with the port left
  out when it is 80. An env value naming the provider so is what wires the
  consumer to it: the consumer reaches it, one way, through fog-wire
  ([isolation](sealed-network.md#wires)).
- `{{public_url}}` in an `env` value is where people open the provider:
  its first route's address under the domain, `https://glass.example.home`.
  `{{url}}` is only good for calls between containers, so a consumer that
  links people to the provider's pages needs this one, and should not ask
  an admin to type it. Because that address follows the domain and the
  provider's route, fog doesn't write the variable into the consumer's
  spec. It sets it at each deploy of the consumer, from the offer as it
  stands then: a connection made before the offer named it gets it at the
  consumer's next deploy, with nothing to reconnect. A name the consumer's
  own config already sets stays the operator's. While the provider has no
  address under a domain the variable is left out, with a line in the
  deploy log, so a consumer treats it as optional. After the domain
  changes, Settings › Network › Domain & HTTPS lists the consumers to
  redeploy.
- `secrets` names what the provider's mint answers. Fog stores the values
  in the consumer's vault and adds the names to its `secrets`.

- `capabilities` are short lines saying what a connected app gets; the tab
  lists them under the provider's icon. Without any, it shows the blurb.

The tab warns, without naming them, when connecting would overwrite a
value the consumer sets by hand. A `{{public_url}}` variable never
overwrites one.

### Wants

A consumer lists every app it can connect to, and the tab lists exactly
those: no other app's offers, and never the app's own. Each want is one
of:

- `offer: <provider>/<offer id>` — the offer is minted for this app.
  `as` renames a variable the offer sets to the name the consumer reads.
- `app: <provider>` — this app is handed the provider's
  [connection](events-contract.md#connections-get-appv1connections)
  (its address, shared credential and path translations), and the
  folders it shares are mounted. Connecting adds the provider to the
  spec's `uses`, which is how an image app such as SABnzbd, which can't
  mint, is connected.

Wants of the same provider are one entry, and one Connect sets up all of
them in one revision. `capabilities` on a want say what this app does
with the provider, and replace the offers' lines on the tab. An app
that is wanted but not installed is still listed, saying to install it.
When a consumer comes to want more of a provider it is already connected
to, the entry offers to update the connection, which sets up only what
is missing. A want is only a suggestion: the operator still connects
each one.

An app that cannot work at all without another says so with `requires`
in its spec, not with a want ([catalog contract](catalog-contract.md)):
fog installs that app first, connects the two itself, and keeps the
required app from being deleted.

#### Signals

An `offer` want can list the named things this app will send the
provider. A home hub tells Herald, the household's notification router, which
kinds of notification it sends, and a person in Herald then picks what
happens for each:

```yaml
# homehub's fog.yaml
integrations:
  wants:
    - offer: herald/notify
      signals:
        - id: laundry.done
          title: Laundry finished
          blurb: The washer finished its cycle.
          urgency: active
```

- `id` is what the app sends by: lowercase letters and digits, in
  segments joined by `.`, `_` or `-`, at most 64 characters. An id is
  listed once in a want.
- `title` is what a person sees, at most 80 characters.
- `blurb` is optional, one sentence about it, at most 200 characters.
- `urgency` is optional: one lowercase word (hyphens allowed, at most 32
  characters) in the provider's own vocabulary. Fog passes it on without
  reading it.

A want lists at most 100 signals, and an `app` want lists none. Fog hands
the list to the provider when the app is connected, in the
[mint](#post-fogintegrations), and again at each of the app's deploys
([`PUT`](#put-fogintegrationsid)), so a signal added in a push reaches
the provider with it. When a want in the spec and one in the repo name
the same offer, the spec's wins whole, signals included.

## The provider's surface

Fog calls the provider at its container's address with the provider's own
`FOG_API_TOKEN` as a bearer token, as for backups. Errors are
`{"errors": ["…"]}`, and fog shows the first one to the operator as
written, so make it a sentence they can act on.

### `POST /fog/integrations`

```json
{ "consumer": "newtab", "offer": "monitoring" }
```

Mint a credential for the consumer, which is a fog app name. When the
consumer's want lists [signals](#signals), the body carries them, as
declared; otherwise it has no `signals` key:

```json
{ "consumer": "homehub", "offer": "notify",
  "signals": [
    { "id": "laundry.done", "title": "Laundry finished",
      "blurb": "The washer finished its cycle.", "urgency": "active" },
    { "id": "door.open", "title": "Door left open" } ] }
```

A provider with no use for them ignores the key. Answer `201`:

```json
{ "id": "8c1e…", "secrets": { "GLASS_API_KEY": "glass_ing_…", "GLASS_READ_TOKEN": "glass_…" } }
```

`id` is opaque to fog and is how fog names the credential from then on.
`secrets` must hold every name the offer declares. If one is missing, fog
revokes the id and applies nothing. Refuse with `422` when the provider
can't mint yet, for example because Glass has no household until its
setup is finished.

### `GET /fog/integrations/{id}`

```json
{ "id": "8c1e…", "active": true,
  "created_at": "2026-10-13T09:00:00Z", "last_activity_at": "2026-10-13T09:41:00Z" }
```

The tab shows the status. `last_activity_at` is when the consumer last
used the credential, or null. `active: false` (revoked in the provider's
own UI) and `404` both show as revoked, with a prompt to reconnect.

### `PUT /fog/integrations/{id}`

```json
{ "signals": [
    { "id": "laundry.done", "title": "Laundry finished",
      "blurb": "The washer finished its cycle.", "urgency": "active" } ] }
```

The [signals](#signals) the consumer sends under this credential, as its
want lists them now. The list is the whole set, and replaces what the
provider held for this credential. Answer `200` or `204`.

Fog calls this at the end of each deploy of the consumer, for every
connected credential whose want lists signals. When a want that listed
some lists none any more, fog sends `{"signals": []}` once, so the
provider forgets them; that includes a deploy whose `integrations` block
fog couldn't read. A want that never listed any gets no call.

The call is best-effort and never fails the deploy. A provider that
takes no signals answers `404` or `405`, which fog ignores. Any other
failure, or a provider that is stopped or out of reach, is a warning in
the consumer's deploy log. A list is sent again at the next deploy; the
empty one is not, since by then the want lists none in either deploy.

### `DELETE /fog/integrations/{id}`

Revoke it and answer `204`. `404` means it is already gone, which fog
treats as done.

### Consent: `"consent": true`

Some credentials belong to a person, not to the operator's choice: a
provider whose users are not fog's operators may want one of its own
people to approve each one. Such an offer adds a step at the provider,
and needs fog to have a domain, so use it only when the operator's click
is not enough:

1. Fog's mint call carries `return_to`, an address on fog with a one-time
   `state` in its query, beside any `signals`. The provider answers `202 {"id": "…", "consent":
   "/connect/<ticket>"}`, where the path is a page on its own console.
2. Fog records the connection as pending and sends the operator's browser
   to that page under the provider's address on the domain. If fog has no
   domain, it refuses and revokes the id.
3. The person approves or declines. The provider sends them back to
   `return_to` with `result=approved` (or anything else for no).
4. Approved, fog claims the credential once with `POST
   /fog/integrations/{id}/claim`, which answers `{"secrets": {…}}` as a
   mint would. A provider answers `409` while nobody has approved, and
   refuses a second claim. Fog spends the `state` before it claims, so a
   reload of `return_to` claims nothing twice. Fog then applies it like
   any other connection and lands the person back on the Integrations
   tab. Applying waits for the consumer, which a deploy of it under way
   holds until it finishes: past a few seconds the person lands on the
   tab with `?connecting=<provider>`, and fog applies it and redeploys
   once the consumer is free. Declined, or on any failure, fog revokes
   the id and forgets it.

A pending connection shows as waiting, and can be cancelled. After 30
minutes it has expired, and connecting again replaces it.

### Whose credential it is

A consented credential is one person's, and the consumer has to find that
person among its own accounts. Fog doesn't say who approved, and the
consumer must not go by email: fog never verifies an address
(`email_verified` is always `false`, [signin-contract.md](signin-contract.md)),
so each fog-client app gives a person its own stand-in under `fog.invalid`,
derived from the `(iss, sub)` it saw — and after fog renews its identity,
one person's stand-ins differ from app to app.

So a provider whose credential belongs to a person answers its
who-am-I endpoint (`GET /api/v1/me` in the household's apps), for that
credential, with the sign-ins linked to the account it acts as:

```json
{ "id": "…", "name": "…", "email": "…",
  "identities": [ { "issuer": "https://fog.example.home", "subject": "person:01J…/01J…" } ] }
```

Every `(issuer, subject)` the account has linked, oldest first — after a
renewal that can be the old `sub` beside the new one. `sub` is the person
address, the same for every client, so the consumer's owner is the one
account of its own linked by any of those pairs; two of its accounts
matching is nobody, and the credential waits rather than be read for the
wrong person. Only the credential holder's own sign-ins, never a list of
everyone's. A consumer that finds nobody keeps the credential unused and
claims it when that person's sign-in is linked there; it may fall back to
an exact email, but never treats an email as proof.

## What fog does

**Connect** (`POST /api/apps/{app}/integrations {provider, deploy}`):

1. Refuse unless the app wants the provider, the provider is installed,
   running, and makes every offer wanted, and something wanted is not yet
   connected.
2. Ask a consent offer's provider first, if one is wanted (one at a time).
3. Mint every other wanted offer through the provider.
4. Write one revision of the app's spec, `integration: connect glass`,
   with the offers' env and secret names, and the provider in `uses` for
   an `app` want. The secret values go to the vault, so the Config tab
   and History show the change like any other.
5. Record each credential (`app_integrations`), and redeploy the app
   when asked and running. Env is read at deploy.

If any step after a mint fails, fog revokes every credential it minted.

**Connect several** (`POST /api/apps/{app}/integrations {providers, deploy}`)
runs steps 1–5 for each provider in turn, but redeploys once, after the
last one, and not after each. Each connect stands on its own: if one is
refused, the others stay connected, and the answer (`{results:
[{provider, error?}], deploying}`) says how each one went. A provider
with a consent offer is refused up front with 409, before anything is
minted, because a round trip has room for only one approval page.

**Disconnect** (`DELETE /api/apps/{app}/integrations/{provider}?deploy=1`)
does the reverse for the whole provider: it revokes each credential at
the provider, removes exactly the env and secret names they set and the
provider from `uses`, and redeploys. A request still waiting for
approval is cancelled. If the provider is
stopped or refuses, fog stops and says so. `?force=1` goes ahead anyway,
for a provider that is gone for good. Deleting the app revokes its
credentials at every provider, best-effort.

A provider that is uninstalled leaves its integrations in place, shown
with that problem, so the operator can disconnect them and clean up the
env.

## From an app's own pages

An app can offer the connection where a person would look for it, in its
own settings, in place of sending them to find the Integrations tab. Fog
tells the app which apps are on the other end of a want with it, and
hands it a link into fog for each one an operator could connect now.
Connecting stays fog's to do: the link opens the consumer's Integrations
tab asking about that one app, and the operator confirms there.

### `GET /app/v1/integrations`

Called with the app's own `FOG_API_TOKEN`, like the rest of `/app/v1`.

```json
{ "integrations": [
  { "app": "hook", "title": "Hook", "role": "consumer", "installed": true, "state": "available",
    "connectUrl": "https://fog.example.home/apps/hook/integrations?connect=stream" },
  { "app": "glass", "role": "provider", "installed": true, "state": "connected" },
  { "app": "sabnzbd", "role": "provider", "installed": false, "state": "available",
    "problem": "Install sabnzbd, then connect it" }
] }
```

The list is the apps this one wants, in the order its wants name them,
then the installed apps that want it, by name. An app hears of no other
app: both ends already name each other in their own declarations, so the
answer tells neither anything new about what is installed.

- `title` is the app's name as people know it, from the catalog. An app
  no catalog lists has none: show `app`.
- `role` is the other app's part. `provider`: this app wants it, and
  connecting changes this app. `consumer`: it wants this app, and
  connecting changes that one. Two apps that want each other are listed
  once for each direction.
- `state` is `available`, `pending` (waiting for a person to approve it at
  the provider) or `connected`. `incomplete: true` on a connected entry
  means the consumer has come to want more, and connecting again adds it.
- `problem` says, in a sentence for a person, why the two can't be
  connected now.
- `consent: true` means connecting takes the person through the
  provider's approval page on the way.
- `restarts: true` means the redeploy stops the consumer for a moment. Most
  apps swap to a new replica without a gap; one with no health check, with
  published host ports, or with `deployStrategy: restart` can't. Say so
  beside the button when the consumer is the app the person is using.
- `connectUrl` is there only when an operator could connect the two now:
  the entry is `available` or `incomplete`, with no `problem`, and fog has
  a domain to be reached at.

Add `?person=<address>` with the address of whoever is looking
(`person:<instance>/<id>`, [sign-in](signin-contract.md)), and fog leaves
`connectUrl` out unless that person is an operator of this household, so
nobody is shown a button they can't use. Without `person`, the link is
there for the app to gate itself. Either way fog asks whoever follows it
to sign in as an operator.

Fog asks no provider anything to answer, so the call is cheap enough to
make as a settings page loads. It doesn't say whether a connected
credential still works. The Integrations tab does.

### The link

Append `&return_to=<url>` to `connectUrl`, percent-encoded, to have the
person sent back when it is done. It must be an `https` page on a host of
one of the two apps. Fog ignores any other address and the person stays
on the tab.

The tab asks about that one app above its lists, with what the consumer
gets from it. On Connect, fog does what the tab's own button does, waits
for the consumer's redeploy to finish, and then goes to `return_to`. A
consent offer goes by way of the provider's approval page and comes back
the same. If the redeploy fails, or the consumer isn't running, the
person stays on the tab, which says so and offers the way back as a
button. "Not now" goes back without connecting.

The app's page shows the new state the next time it asks
`GET /app/v1/integrations`. When the app is the consumer, it was
redeployed to get there, so it starts with the connection in its
environment.
