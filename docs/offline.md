# When the Internet is down

A fog is in a house, and so is nearly everything it does: the apps, Drive,
sign-in, the nightly backups. None of that needs the Internet. What does is
the part that reaches out — updates, offsite copies, other households,
phones — and one thing that only looks local: the names.

This page is what fog does about an outage, in the order it happens.

## The names are the weak point

`photos.<domain>` is a record in a public DNS zone, holding a LAN address.
A device at home resolves it by asking the Internet, so when the Internet
goes, the name goes with it, though the app is running in the next room.
Passkeys are bound to the name and go too.

Three things stand against that, cheapest first:

- **The record's TTL is a day** (`cloudflare.TTLLAN`), the longest
  Cloudflare allows. A device that used a name in the last day keeps it.
  The cost is a box given a new LAN address: devices may hold the old one
  for up to a day, so give the box a DHCP reservation.
- **A rewrite on a DNS server the house already runs.** Two entries,
  `<domain>` and `*.<domain>`, both to fog's LAN address, and that server
  answers the names itself.
- **Fog as the house's DNS server** (Settings › Network › DNS,
  `internal/homedns`). It answers the domain from what it already knows,
  follows the box to a new address, and needs no entry per app. It also
  takes rewrites and blocklists, in AdGuard Home's rule syntax, and can
  import both from an AdGuard Home. Off by default; the router has to hand
  out fog's address as the DNS server for it to do anything.

Until one of the last two is in place, the Inbox carries an informational
issue saying so.

Fog's own calls to its apps (back-channel sign-outs, SCIM) and each app's
calls to `fog.<domain>` do not depend on any of this: the first dial this
machine when the name will not resolve, and the second is pinned in every
app's container.

## One judge

`internal/connectivity` probes three hosts every 30 seconds — the ones fog
already contacts to learn its public address, unless `connectivity_anchors`
names others — and moves between states with hysteresis:

    online ──(every anchor fails, 3 rounds)──▶ offline
    offline ──(any anchor answers, 2 rounds)──▶ catching up ──▶ online

Addresses answering while names do not is a fourth state, `dns-failing`,
which pauses nothing: the link is up and the resolver is not.

The state is on `/api/system` and `/api/connectivity`, goes out as
`fog.connectivity` on the [event stream](events-contract.md), and each
outage is kept with its start and end. `FOG_CONNECTIVITY=offline` forces it
for development.

## While it is down

The question each feature asks is per destination
(`Monitor.Unreachable`): a git server on the LAN, an object store on the
NAS and a self-hosted ntfy keep working. Only what is on the Internet
waits, and waiting is not failing — no failure streak, no notice blaming a
token or a peer, no backoff to sit out afterwards.

- Release checks, app update checks, catalog fetches, the DNS record's
  upkeep, offsite sync and verification, federation heartbeats and
  outboxes, and shared-folder pulls skip their pass.
- An alert that cannot be pushed is held and sent on the return. It is in
  the Inbox either way.
- No web push is attempted, and a push that never reached the push
  service never counts against a subscription.
- A copy that cannot be reached is "could not be checked", never "failed
  verification".
- The household is told once: one Inbox notice and a band on every page,
  saying since when and what is waiting.
- "Check for updates" and its kin answer at once with the last result.
- A git-built app still deploys, from the source fog already has.
- Thumbnails of files another household holds are not asked for, and a
  peer that just failed to answer is left alone for a minute, so a folder
  of such files costs one dial and not one per file.
- A NAS share whose mount helper is missing says so at once; the helper is
  not sent for until the Internet is back. (The USB image carries both
  helpers, so this is only a server installed another way.)
- An app update whose pull stops partway puts the app's image tags back:
  the next deploy is of what the app runs now, not of half an update.

## When it returns

One run, in order, each step a few seconds after the last
(`cmd/fogd/catchup.go`): names and reach; the held alerts, after one
summary; sign-outs owed to apps; offsite — a rewrap owed to a locker, a
probe, the backlog, then verification; other households; updates last. The
state reads "catching up" until it finishes. A drop in the middle stops it
where it is, and the next return starts from the top.

## What an outage still costs

- A device that has not used a name within the record's TTL cannot find
  it, unless the house's DNS server answers it.
- A device using its own resolver — a browser's secure DNS, iCloud Private
  Relay, a hard-coded 8.8.8.8 — bypasses the house's DNS server and is in
  the same position.
- The wildcard certificate cannot renew. It is renewed a month ahead, and
  the Inbox says so when under two weeks remain.
- Nothing new can be installed from a registry that is on the Internet.
- Error reports forwarded to another household wait in a queue of 1,000
  per peer. Past that the oldest are dropped, and the Inbox says so while
  it is happening.
