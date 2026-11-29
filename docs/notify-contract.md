# Notifying a person

fog reaches one of the household's people where they asked to be reached:
Web Push to the browsers they subscribed, and their own ntfy topic. This is
fog's, not any one feature's. fog tells a person about their own sign-in
through it; an app tells them about what is theirs in it, as Fin might when
a bill is due.

A notification is a title, a line and a link, nothing more. Whoever sends it
chooses the words and keeps them to what the person would want on a lock
screen: the browser vendor's push relay and the ntfy server both see them.

## What a person sets

`GET` and `PUT /api/people/me/notifications`, with the person's own browser
session:

```json
{
  "pushEnabled": true,
  "ntfyTopic": "kim-phone",
  "dnd": { "enabled": true, "start": "22:00", "end": "07:00", "tz": "Europe/London" }
}
```

- `pushEnabled`: deliver Web Push to the browsers this person subscribed.
- `ntfyTopic`: a topic on the household's ntfy server (Settings ›
  Notifications) that only this person subscribes to. One path segment:
  letters, digits, `-` and `_`, at most 64.
- `dnd`: a daily quiet window, in `tz` (the server's zone when empty). A
  window whose end is before its start crosses midnight. Inside it, only an
  *urgent* notification is sent: one that names the person, or is about their
  security.

These are a share of the person's preferences; another share is saved by
its owner, and saving one never changes another.

Moving the ntfy topic or turning push off changes where the person hears
about their own sign-in, so it takes the browser's session proven within 10
minutes (`409` with code `reauth_required` otherwise). Turning push on only
adds a channel.

## A browser's subscription

- `GET /api/push/vapid` answers `{"publicKey": "…"}`, the application server
  key to subscribe with. The keypair is minted on first use and kept in the
  vault.
- `PUT /api/push/subscription` with `{"endpoint", "keys": {"p256dh", "auth"}}`
  files this browser's subscription for the person signed in to it. The
  endpoint must be a public https address: fog checks it now and again on the
  address actually dialed at each send, so a subscription can never make fog
  dial its own network.
- `DELETE /api/push/subscription?endpoint=…` removes one, named by its
  endpoint. Only the browser that made a subscription knows its endpoint, so
  nothing else can silence it.

A subscription goes with the session that filed it: signing the browser out
ends its pushes. The page files its subscription again on every load, so
signing back in is all it takes. An endpoint is one browser's — filed again
by whoever uses that browser next, it is theirs.

These routes take the browser's own fog session
(docs/signin-contract.md), nothing else: how a person is notified is the
browser's own to change.

fog drops a subscription the push service says is gone (`404` or `410`), one
whose endpoint turns private, and one that has failed twenty sends.

## What the browser receives

The service worker (`/sw.js`) is handed:

```json
{ "title": "Electricity bill due", "body": "Due Friday — open Fin to see it.", "url": "https://fin.home.example/bills/01J…", "tag": "app-fin-bill-01J…" }
```

It shows the title and body, and a tap opens `url`: a path on fog, or an
`https` page of an app. A newer notification with the same `tag` replaces the
older one on screen.

## What fog sends on its own

- **Sign-in changes.** Every change to a person's credentials or sessions —
  a sign-in, a password set, a passkey added or removed, a session ended —
  is sent to that person as urgent, linking to Settings › Your sign-in.

## An app notifying a person: `POST /app/v1/notify`

An app with `notify` in its `uses` (the operator grants it under Config ›
App access) reaches the household's people the same way. It authenticates
with its `FOG_API_TOKEN`:

```json
{ "notifications": [
  { "to": "person:01J…/01J…", "title": "Kim in Family", "body": "New message",
    "url": "/rooms/01J…", "tag": "room-01J…", "urgent": false }
] }
```

| field    | rules |
|----------|-------|
| `to`     | a person of this household: their person address, or their handle. Another household's people are not this fog's to notify |
| `title`  | required, at most 200 characters |
| `body`   | at most 500 |
| `url`    | where a tap goes: a path on the app's first host, or an `https` URL on one of its own hosts. Left out, the app's front door. Nothing else is accepted |
| `tag`    | at most 100; fog scopes it to the app (`app-<name>-<tag>`), so two apps never replace each other's notifications |
| `urgent` | not held back by the person's quiet hours. For what names the person |

Between 1 and 100 notifications a call; a later one for the same person
replaces an earlier one in the same call. The answer is
`202 {"accepted": n, "sent": k}`: how many people were named, and how many
had a channel to try. It never says who — an app does not learn which
people turned notifications on. A person who turned nothing on is simply
not reached, and that is not an error.

The words are the app's, and so is what they give away: a notification
passes through the browser vendor's push relay or the ntfy server. An app
that holds what it cannot read (end-to-end encrypted messages, say) names
who sent it, never the text.

Notifying is a courtesy, not a transaction: treat a failure as non-fatal.
