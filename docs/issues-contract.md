# fog-issues/1

An app says what is wrong with it, and fog files it among its own issues: in
the Inbox, acknowledged and resolved like any other, pushed when it is
critical, and there for the mechanic to be pointed at.

fog's own checks compare what should be true with what it can see: specs,
mounts, versions. An app knows what fog can't: that a machine it depends on
has gone, that a mailbox stopped answering, that a job has failed all week.
This is how it says so.

The app never calls fog for this. fogd asks, on its own schedule:

```
fogd ── GET /fog/issues ──▶ think
        bearer: think's token
```

## Declaring it

In the repo's `fog.yaml`:

```yaml
issues:
  contract: fog-issues/1
```

fog records it at each deploy, and it appears in the app's `contracts` in the
home view (docs/home-view.md). Only a git app has a `fog.yaml`, so only a git
app can declare it. An app that stops declaring it has everything it reported
resolved.

## What the app serves

### `GET /fog/issues`

It authenticates fog's call with the app's own `FOG_API_TOKEN` as a bearer, as
every `/fog/*` contract does, and should refuse anything else. It answers
`200` with everything that is wrong **now**:

```json
{ "issues": [
  { "id": "machine-no-address-5328a467", "severity": "warning",
    "title": "studio can't be asked for a model",
    "detail": "studio reports to think but gives no address on the network, so no request can be sent to it.",
    "fix": "Restart think on studio.",
    "url": "/" }
] }
```

| Field | Meaning |
|---|---|
| `id` | Required. `^[a-z0-9][a-z0-9._-]{0,79}$`, unique in the answer. It is the issue's identity: keep it the same for as long as the same thing is wrong, and an acknowledgement holds. An issue without a valid id, or with one already used in the answer, is skipped. |
| `severity` | `info`, `warning` or `critical`. Anything else is `warning`. A critical issue is pushed to the operator when it first appears, and again if it comes back after resolving. |
| `title` | Required, not blank. Clipped to 200 characters. An issue without one is skipped. |
| `detail` | What is wrong, in sentences. Clipped to 2000 characters. |
| `fix` | What to do about it. Clipped to 2000 characters. |
| `url` | Where the fix is: a path on the app, which fog makes absolute against the app's first host (`https://<host><path>`). Left out, or anything but a plain path, or for an app with no route, the issue links to the app's page in fog. |

At most 50 issues are taken from one answer. Past these limits an answer is
trimmed, not refused.

The answer is the whole truth each time. An issue that was in the last answer
and isn't in this one is resolved; `{"issues": []}` says nothing is wrong and
resolves them all. There is nothing to send when something clears.

The words are the app's own, and fog shows them as such: title, detail and
fix are shown as the app wrote them (detail and fix as Markdown), and a
critical title goes out in a push. Keep them to what the operator should
read on a lock screen.

## When fog asks

Every two minutes, each app within five seconds and several at once, so a
slow app delays nobody else. An issue an app starts or stops reporting shows
in fog within about that long. A scan asked for from the Inbox asks the apps
too.

An app that can't be asked is not an app with nothing wrong. When it isn't
running, doesn't answer in time, answers anything but `200`, or answers
something that isn't `{"issues": [...]}`, fog leaves what it reported before
exactly as it was, neither resolved nor filed again, and asks again next
time.

## What fog makes of it

Each is an issue of kind `app-reported`, in the category *Reported by an
app*, scoped to the app and identified by the app and the `id`. From there it
is an issue like any other (`GET /api/issues`, the Inbox's Issues tab):

- it can be acknowledged, and stays quiet while the app goes on saying the
  same thing; if its severity or words change, it surfaces again;
- when the app stops reporting it, it resolves, and if the app reports the
  same `id` later it recurs;
- uninstalling the app removes its issues with it.
