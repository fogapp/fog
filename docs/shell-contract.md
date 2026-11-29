# fog-shell/1

An app takes a place in fog's own pages: an entry beside Home and Inbox, a
count on it, and something it does with a person. fog draws all of it. The
app only says what it has, in its `fog.yaml`, and answers one question when
asked.

An app lives on its own address, so its entry opens there, in its own tab.
fog never embeds an app's page in its own.

## Who sees an app

fog lists, for each signed-in person, the apps they may open: every app with
a front door on the household's domain that fog decides sign-in for — one
that signs people in with fog (docs/signin-contract.md), or one behind
fog's gate — and whose sign-in policy lets that person in. This needs no
declaration; it is what the member's Apps page shows. An app fog does not
guard is not fog's to offer anyone.

`GET /api/shell`, with the person's session, answers:

```json
{ "apps": [
  { "app": "fin", "url": "https://fin.home.example",
    "nav": { "label": "Fin", "icon": "wallet", "url": "https://fin.home.example/", "badge": 3 },
    "person": { "label": "Split a bill", "url": "https://fin.home.example/with/{address}" } },
  { "app": "wiki", "url": "https://wiki.home.example" }
] }
```

## Declaring it

```yaml
shell:
  contract: fog-shell/1
  nav:
    label: Fin               # at most 40 characters
    icon: wallet             # one of the names below; anything else gets the default
    path: /                  # on the app's first host; "/" when left out
    badge: true              # the app answers GET /fog/shell
  person:
    label: Split a bill
    path: /with/{address}    # {address} is the person's address, percent-encoded
```

fog records the block at each deploy, as far as it is sound: a part it will
not show (no label, a path that leaves the app) is dropped and the deploy
log says so. Only a git app has a `fog.yaml`, so only a git app can declare
it.

Icons: `message-square`, `calendar`, `rss`, `film`, `home`, `book`,
`wallet`, `image`, `music`, `file-text`, `users`, `bell`, `star`,
`layout-grid` (the default).

### `nav`

The entry shows in the operator's sidebar beside fog's own pages, and on a
member's Apps page, for everyone the app lets in.

### `badge`: `GET /fog/shell?person=<address>`

When `nav.badge` is true, fog asks the app for its count for the person
looking, with the app's own `FOG_API_TOKEN` as a bearer, as every `/fog/*`
contract does. `person` is the person's address
(`person:<instance>/<id>`, docs/signin-contract.md). The app answers:

```json
{ "badge": 3 }
```

`0` shows nothing. fog asks when the page loads, each minute after, and
when the tab comes back, and gives every app together a second and a half:
an app that is slow, down, or answers anything else simply shows no count.
Keep the answer cheap. fog keeps no cache.

### `person`

What the app does with a person. fog hands it to the other apps: each entry
of `GET /app/v1/people` carries, in `actions`, every other app's action on
that person — `{app, label, url}` with the address already in place — so an
app showing someone's page can offer "Split a bill" without knowing Fin exists.
An app is never told its own action back.

A person may belong to a paired household. The app decides what its page
makes of an address it does not know.
