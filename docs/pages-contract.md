# fog-pages/1 — what a link to an app's page says

Somebody pastes a link to one of the household's apps into another app, and
that app wants to know what the page says: an agent in Crew asked about a
Devop issue. It can't open the page itself. Every app's pages sit behind
fog's sign-in, which signs in a person's browser and nothing else, and most
are drawn in the browser, so a fetch returns an empty shell.

So the app the page is in says what it says. An app that declares
`fog-pages/1` answers, for a path of its own, the page's title and text; an
app granted `pages` asks fog for a link, saying who gave it and who else will
see what it makes of it; fog finds the app the link is to, vouches for the
people, and asks it.

Three rules hold it:

- **Nobody reads more through a link than they could open.** A page is read
  as the person who gave the link, and fog proves it is them: a live fog
  session of theirs that signed in to the app asking. A link to somebody
  else's page reads nothing they couldn't open themselves.
- **Nor is it shown to anybody who couldn't.** The page's app also says which
  of the others the asking app named may open it (`seen_by`), and the asking
  app shows what came of the page to those people only.
- **It stays in the house unless the operator says otherwise.** What a page
  says is house-only: the asking app never sends it to a model outside the
  house. The operator widens that for one app's pages, on that app's Config ›
  App access; neither app can.

Nothing here changes anything: a page is only read.

## The provider: declaring

```yaml
# devop's fog.yaml
pages:
  contract: fog-pages/1
```

Fog reads it at each deploy. An app that doesn't declare it is answered for
with "Devop doesn't let other apps read its pages."

Don't declare it in an app whose pages are one person's things — mail,
money, a calendar. Whatever an app answers is shown to whoever it lists in
`seen_by`, so each page must be one whose readers the app can name.

## The provider: `POST /fog/pages`

Bearer: the app's own `FOG_API_TOKEN`, fog calling, as for every `/fog/*`.

```json
{
  "path": "/issues/7c1e2a90-…",
  "query": "tab=report",
  "for": [
    { "address": "person:01J…/01J…", "sub": "person:01J…/01J…", "roles": ["member"], "poster": true },
    { "address": "person:01J…/01K…", "sub": "person:01J…/01K…", "roles": ["operator"] }
  ]
}
```

| Field | Meaning |
|---|---|
| `path` | The link's path, as it was escaped. Fog serves an app at the root of its host, so it is the app's own path. |
| `query` | The link's query string, unparsed; absent when it had none. |
| `for` | Who the page is read for. The first is always the person who gave the link (`poster`). `sub` is what the app's [sign-in](signin-contract.md) knows each by, and `roles` their role in the app, by the same policy fog signs them in with. Fog leaves out anybody that policy refuses, and anybody not of this household. |

Answer with what the **poster** sees, and only if the poster may see it:

```json
{
  "title": "Checkout fails when the cart has a gift card",
  "kind": "issue",
  "text": "Opened 2026-12-16 by Glass. State: investigating.\n\n…",
  "updated_at": "2026-12-17T09:12:00Z",
  "seen_by": ["person:01J…/01J…", "person:01J…/01K…"]
}
```

| Field | Meaning |
|---|---|
| `title` | What the page is called, as a person sees it. |
| `kind` | Optional: one lowercase word for what it is (`issue`, `finding`, `board`). |
| `text` | What it says: plain text or Markdown, as a person would read it. Its content and the state of what it shows; never its controls, its navigation or its markup. Fog cuts it at 64 KiB. |
| `updated_at` | Optional: when what it shows last changed. |
| `seen_by` | The addresses in `for` that may open this page, by the app's own rules. Fog keeps only addresses it asked about, and always the poster's. |

Or refuse, with a sentence the asking app may pass on as it is:

- `404 {"errors": ["Of Devop, an issue or a system can be read from its link."]}`:
  no such page, or one this contract doesn't read. Say what can be read.
- `403 {"errors": ["You can't open that issue."]}`: the poster may not see it.
  Never say what the page holds.

Anything else is a failure. Answer within 5 seconds; fog gives up at 8.

A page whose text depends on who is looking is read as the poster sees it,
and `seen_by` holds only those who would see the same.

## The consumer: `POST /app/v1/pages`

Bearer: the app's own `FOG_API_TOKEN`. Only for an app with `pages` in its
`uses` ([events-contract.md](events-contract.md#declaring)), which the operator
grants under Config › App access, *Read other apps' pages*.

```json
{
  "url": "https://devop.home.example/issues/7c1e2a90-…",
  "poster": { "sid": "4f0c…" },
  "with": ["person:01J…/01K…", "person:01J…/01L…"]
}
```

| Field | Meaning |
|---|---|
| `url` | The link, as it was given. |
| `poster.sid` | The `sid` of the fog session the person who gave the link signed in to this app with: the claim in the ID token it was given ([signin-contract.md](signin-contract.md)). |
| `with` | Everybody else who will see what this app makes of the page, by person address; at most 200. Naming people only adds to what the page's app is asked, never to what is read. |

`200`: the provider's answer, with three fields added:

```json
{
  "title": "…", "kind": "issue", "text": "…", "updated_at": "…",
  "seen_by": ["person:01J…/01J…"],
  "app": "Devop",
  "public_url": "https://devop.home.example",
  "reach": "house"
}
```

`reach` is `house` unless the operator lets the page's app's pages leave the
house, when it is `anywhere`. An app that sends text to models outside the
house sends one with `reach: house` only to the household's own.

Show what you make of the page to the people in `seen_by`, and to nobody
else. What you write after reading it is the page's as much as the page is.

Refusals are `{"error": "…"}`, a sentence for a person:

| Status | When |
|---|---|
| `403` | No `pages` grant. Or `poster.sid` is no live session that signed in to this app, or its person is suspended: "Whoever posted that link isn't signed in here any more." Or the page's app won't let the poster in: "You can't open Devop." Or the page's app's own `403`. |
| `404` | The link's host is none of the household's apps: "That address isn't one of this household's apps." Or the app doesn't declare the contract: "Hub doesn't let other apps read its pages." Or the page's app's own `404`. |
| `502` | The page's app didn't answer, or answered nothing readable: "Devop couldn't say what that page says just now." |

Fog keeps an answer, and a refusal, for 10 seconds, by the page and the
people it was read for: agents reading one link at once make one call. A
failure isn't kept.

A sign-out ends what a session can read at once: the session is looked up at
every call, and is never kept.
