# Pages — what a link to an app says, for an app that reads it

*Proposal, 2026-12-17. Status: accepted with the decisions in §7, and built
the same day: the contract as it stands is [pages-contract.md](pages-contract.md).
Fog's own refusals are `{"error": "…"}` as on the rest of `/app/v1`; a
provider's are `{"errors": […]}` as on every `/fog/*`.*

Somebody pastes `https://devop.example.home/issues/7c1e…` into Crew and asks
an agent about it. The agent can't open it: every app's pages sit behind the
gate, which signs in a person's browser and nothing else, and most pages are
drawn in the browser, so even a signed-in fetch returns an empty shell. Today
Crew keeps a hand-written table of which paths in Devop and Glass it can turn
into an API call (`Connections::Pages`), and every other page, and every other
app, is refused.

**The one-sentence design:** an app that declares `pages: fog-pages/1` answers
`GET /fog/pages?path=…` with what that page says, as text, *as the people it is
read for would see it*; fog finds the app from a link's host, proves who posted
the link, and asks it, on behalf of a consumer the operator granted `pages` in
its `uses`, through one call: `POST /app/v1/pages`.

A consumer then reads a link to *any* app that implements the contract,
installed today or next year, with no table of its own and no credential per
app.

---

## 1. What is already there

| Already in fog | Where | What it gives this plan |
|---|---|---|
| Calling an app's `/fog/*` with its own `FOG_API_TOKEN` | `internal/appcall` | The call to the provider |
| Grants on the app-facing surface, in the spec | `Spec.Uses` (`drive`, `notify`, `home`) | Who may read pages |
| Each app's public host | routes, `{{public_url}}` | A link's host → which app |
| Declared contracts in `fog.yaml`, read at each deploy | `docs:`, `signin:`, `integrations:` | Who answers |

Nothing new holds a secret. A provider never learns who the consumer is beyond
what fog tells it, and a consumer never holds a provider's token.

## 2. Principles

- **Nobody reads more through a link than they could open.** A page is read
  for a person, the one who posted the link, and fog proves it is them: a live
  fog session of theirs that signed in to the consumer. Pasting a link to
  somebody else's page reads nothing they couldn't open themselves.
- **Nor is it shown to anybody who couldn't.** A page is read as the poster
  sees it, and the provider also says which of the others who will see the
  answer may open it (`seen_by`). The consumer shows what came of the page to
  those people only; to everyone else it is a locked line. Naming more people
  only adds to what the provider is asked, never to what is read, so only the
  poster needs proving.
- **Text, not markup.** What the page *says*, as a person would read it: its
  title, its main content, the state of what it shows. Never controls, never
  navigation, never HTML.
- **It stays in the house unless the operator says otherwise.** Every page's text
  is house-only: a consumer never sends it to a model outside. The operator
  widens it per provider app (the app page's *Pages may leave the house*), never
  the provider and never the consumer.
- **Read-only, by construction.** `GET` only; the provider runs no action, starts
  no job, and marks nothing read.
- **Refusals are sentences.** A page that can't be read says why in words a
  model can relay: "That is Devop's settings page, which isn't readable; an
  issue or a system is."

## 3. The provider

### Declaring

```yaml
# devop's fog.yaml
pages:
  contract: fog-pages/1
```

### `POST /fog/pages`

Bearer: the provider's own `FOG_API_TOKEN` (fog calling, as for every `/fog/*`).

```json
{
  "path": "/issues/7c1e…",
  "query": "tab=report",
  "for": [
    { "address": "person:01J…/01J…", "sub": "…", "roles": ["member"], "poster": true },
    { "address": "person:01J…/01J…", "sub": "…", "roles": ["guest"] }
  ]
}
```

`path` is the link's path below the app's root, `query` its query string,
unparsed. `for` is who the page is read for, as fog vouches: each person's
address, their `sub` at this app (what its sign-in knows them by) and their
roles at it, by the same policy the gate and sign-in run. Fog leaves out nobody
the consumer named. The provider answers with what the **poster** sees, and
only if the poster may see the page; and says, by its own rules, which of
everyone in `for` may see it too.

`200`:

```json
{
  "title": "Checkout fails when the cart has a gift card",
  "kind": "issue",
  "text": "Opened 2026-12-16 by Glass. State: investigating.\n\n…",
  "updated_at": "2026-12-17T09:12:00Z",
  "seen_by": ["person:01J…/01J…"]
}
```

| Field | Meaning |
|---|---|
| `title` | What the page is called, as a person sees it. |
| `kind` | One lowercase word for what it is (`issue`, `finding`, `app`, `board`), for a consumer's own words. |
| `text` | What it says, plain text or Markdown, at most 64 KiB; the provider cuts and ends with `…` past that. |
| `updated_at` | Optional: when what it shows last changed. |
| `seen_by` | The addresses in `for` that may open this page, the poster always among them. One the provider doesn't know by its `sub` is left out. |

`404 {"errors": ["…"]}` — no such page, or a page this contract doesn't read,
with a sentence saying what can be read. `403 {"errors": ["…"]}` — the poster
may not see it, said without what the page holds ("You can't open that
issue."). Anything else is a failure, which fog passes on as `502`.

A provider answers within 5 seconds; fog gives up at 8.

### fog-client

`FogClient::Pages` (Rails): a route and a small DSL, so an app writes only the
readers:

```ruby
FogClient::Pages.draw do
  page %r{\A/issues/(?<id>\h{8}-…)\z}, kind: "issue" do |m|
    issue = Issue.find(m[:id])
    poster.user.can_see?(issue) or refuse "You can't open that issue."
    { title: issue.title, text: IssueText.for(issue), seen_by: readers.select { |one| one.user.can_see?(issue) } }
  end
  otherwise "Of Devop, an issue or a system can be read from its link."
end
```

It authenticates `FOG_API_TOKEN`, maps each of `for` to the app's own user by
`sub` (`poster`, `readers`; one it doesn't know is left out, and an unknown
poster is refused), runs the first matching reader,
and renders the envelope and refusals.

## 4. fog

### `POST /app/v1/pages`

Bearer: the consumer's `FOG_API_TOKEN`. Answered only for an app with `pages`
in its spec's `uses` (`apps.UsesPages`), which is the operator's grant.

```json
{ "url": "https://devop.example.home/issues/7c1e…",
  "poster": { "sid": "…" },
  "with": ["person:01J…/01J…"] }
```

1. **The poster.** `sid` is the fog session the consumer's own session was
   signed in with (the `sid` in the ID token it was given). Fog answers only if
   that session is live, its person is not suspended, and it signed in to *this*
   consumer (`oidc_session_clients`): a consumer can read only for somebody
   signed in to it now, and only as them. A sign-out, a suspension or the
   session's 30 days end it. Wrong in any way →
   `403 {"errors": ["Whoever posted that link isn't signed in here any more."]}`.
2. **Who else.** `with` names the other people who will see the answer, by
   address. Each must be a household person or a visitor fog knows; nobody is
   dropped. They need no proof: naming them only narrows.
3. Parse `url`; find the app whose route serves its host (and path prefix).
   None → `404 {"errors": ["That address isn't one of this household's apps."]}`.
   The app hasn't declared `fog-pages/1` → `404` with
   "<App> doesn't let other apps read its pages."
4. Fog makes `for` from the poster and `with`. A poster whom the app's policy
   refuses outright → `403` "You can't open <App>.", without calling it; anyone
   else it refuses is left out of `for`, and so of `seen_by`.
5. Call the provider through `appcall`, and hand the answer back with `app`,
   `public_url` and `reach` (`house` unless the operator widened this
   provider) added; a provider's refusal passes through as written.

Answers are kept for 10 seconds, keyed on the provider, path, query and the
set of people in `for`, so agents reading one link at once make one call. A
refusal is kept too; a failure isn't.

The consumer's own pages are answered too: an agent in Crew may be shown a
link to Crew.

Every call is counted per consumer and app (the app page's Connections card,
"read 41 pages in Devop this week"), never with a path.

### In the UI

The app page shows **Reads other apps' pages** under its grants, with the
switch the other `uses` have. An app's page lists "Its pages can be read by
other apps" when it declares the contract.

## 5. Crew

- **Who posted it.** A message records the fog `sid` of the session it was
  posted from (`ApiSession#oidc_sid`). One posted with an API token, over MCP or
  by an agent has none, and its links aren't read as anybody: the agent says it
  can't open that page.
- **Who will see it.** `with` is everybody who can read the room the answer
  lands in (`Rooms::Audience`), people only. A link read in a session is read
  for the session's audience (`WorkSession#opens_to?`), with the person who
  posted it in the session's room, or who started it, as the poster.
- `Fog::Pages.read(url, poster:, with:)` asks `/app/v1/pages`, and replaces
  `Connections::Pages`' table; `read_page` uses it for any link fog answers.
  `reach: house` text is house-only, held by `Intelligence::Choice` like any
  other (CLAUDE.md invariant 1), and what an agent writes after reading it is
  house-only too.
- **Read before answering.** A link to a household app in a person's message is
  read once, as it is heard, and put before the agents that answer it (fenced as
  `Tools::Untrusted`), so whether it is read no longer rests on the model
  choosing to. Only links a person gave (`Links.found`), at most three a message.
- **Shown only to those who may see it.** What an agent writes after reading a
  page, in talk or at work, is a message with `readers`: the people in
  `seen_by` (and every agent). Below.
- One person's apps (Office, Stamp, Fin, Clerk, Eave) stay out for now even if
  they declare the contract: invariant 17 keeps their pages to a session their
  owner started, and that is its own change.
- `fog.yaml` asks `uses: [pages]`.

## 5a. A message only some can read (Crew)

The agent answers as it would for the poster, and nobody is told "not
everybody can see that". Whoever in the room isn't in `seen_by` sees the
message's author and time, a lock before it, and its lines blocked out; the
others read it whole.

- **The record.** `messages.readers`: the ids of the people who may read it, or
  null for everyone in the room. It is fixed when the message is posted, from
  `seen_by`; somebody who joins later, or who was outside `with`, is not in it.
  A person's own message never has readers.
- **One rule.** `Message#readable_by?(user)` and `Message.readable_by(user)`
  (SQL) say who may read the words. Everything that hands words out goes
  through it, and is given a viewer to do so:
  `MessageSerializer.message_json(message, for:)` sends `restricted: true`, an
  empty `body`, no `data`, attachments, link cards or GIF, and a rough `size`
  (`short`, `long`) for the bars; a thread's `last_reply` does the same, and so
  do search, unread previews and the MCP tools.
- **Live.** A restricted message, an edit of one, and the words of a turn that
  will land restricted (`TurnSerializer` with `text:`) are sent to each person's
  own stream, whole or locked, never to the room's.
- **What comes after.** A turn that is shown a restricted message is itself
  restricted to the same readers, or fewer: answering it, taking it up
  (`Involved`), in an `Aside`. A turn not restricted is shown it as
  `[a message not everybody here can read]` (`Conversation::Context`, the one
  place, as for private text). `Memories::Reflect` never learns from one, and
  `Recollection` never brings one up elsewhere. Chatter never draws on one.
- **Its look.** A lock (`lucide` `Lock`) before the line, and the text as solid
  bars in the muted ink, one per rough line, with no words under them to
  select or copy. The lock's hint: "Only people who can open the page it came
  from can read this."
- **Holds.** A request spec that a person outside `readers` gets no word of it
  from any door: the room's messages, a thread, search, Live, MCP.

## 6. Order of work

1. This contract, `apps.UsesPages`, `/app/v1/pages` and the app-page switch (fog).
2. `FogClient::Pages` (fog-client).
3. Devop: issues, systems. Glass: findings, apps, monitors.
4. Crew: `Fog::Pages`, reading up front, `Connections::Pages` and the
   `devop/read` want retired.
5. Hub, Stream and the rest, each in its own time.

## 7. Decided

- Every page is house-only unless the operator widens a provider (2026-12-17).
- A page is read for the person who posted the link, proven by their live fog
  session, and for everyone who will see the answer; the provider answers only
  if all of them may see it (2026-12-17).
- Fog keeps an answer 10 seconds (2026-12-17).
- The agent answers fully; whoever may not see the page sees the message
  locked and blocked out, never told why in words (2026-12-17).

## Questions

- A visitor from another household: most providers don't know them, so they
  are left out of `seen_by` and see the message locked.
- `readers` is fixed when the message lands. Somebody given access to the page
  later still sees it locked; asking again re-reads it.

## 8. Not in this plan

- Pictures. A page's text only; a chart is described by its numbers if at all.
- Writing. Nothing here acts on an app; `Tools::Reaching` stays the only way.
- Other households' apps. A link to a peer's fog is a web page like any other.
