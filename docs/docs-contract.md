# fog-docs/1

An app's manual: how to use it, how to fix it, and how it works, written
once in its repo and read by whoever is stuck, a person in the app, an
operator in fog, or an agent over MCP.

Most of what a reader needs about an app, fog already knows: the commit
that is running, its spec, what it injects, which contracts the app
implements, what it is connected to, whether its last backup ran. So a
manual is assembled from three layers, and the app writes only the first:

| Layer | Written by | From | Current as of |
|---|---|---|---|
| **Authored** | the app | its manual directory | the deployed commit |
| **Derived** | fog | the spec, `fog.yaml`, the contracts, the API and MCP descriptions | the deployed commit |
| **Live** | fog | this server: hosts, connections, issues, backups | the moment it's read |

An app never writes what fog can derive. The environment it is given, its
volumes, routes, sign-in, backups and integrations are written by fog from
the same records fog acts on, so they can't drift from what is running.

Fog serves all three layers, with its own docs, through every door below.

## Declaring it

In the repo's `fog.yaml`:

```yaml
docs:
  contract: fog-docs/1
  dir: manual                          # the default; may be left out
  openapi: swagger/v1/openapi.yaml     # optional
  errors: manual/errors.yaml           # optional
```

| Field | Meaning |
|---|---|
| `contract` | `fog-docs/1`. |
| `dir` | The manual's directory, relative to the repo root. Default `manual`. A design proposal, an audit or a note for the app's developers doesn't go here: this directory is what is served to the household. |
| `openapi` | An OpenAPI 3 document in the repo. Fog renders it as the app's API reference. Rswag apps already have one at `swagger/v1/openapi.yaml`. |
| `errors` | The app's error codes (below). |

The manual is read from the checkout the last deploy built, never fetched
on demand: what it says is what is running. Only a git app has a
`fog.yaml`. An image app's manual is carried by its catalog entry
(docs/catalog-contract.md), from a later version of this page.

## The manual

```
manual/
  overview.md          required
  tasks/*.md           at least one
  troubleshooting.md   required, or, grouped, troubleshooting/*.md
  concepts/*.md        optional
  errors.yaml          optional
```

- **`overview.md`**: what the app is for and who uses it. Its parts, in the
  person's words, each with the screen it lives on. What it connects to,
  by what each connection is for (below, "Other apps"). Not the install:
  fog does that, and derives the page that says so.
- **`tasks/`**: one page per thing a person sets out to do, named for it:
  "Add a library", "Watch on a TV". Steps, numbered, from the screen they
  start on. One task a page; a page that needs "and then, separately"
  is two pages.
- **`troubleshooting.md`**: one entry per symptom (below). A manual with
  more entries than one page reads well groups them instead, a page per
  part of the app ("Connections and background work", "Proposals and
  filing"), in `troubleshooting/`; each page's entries are written the same
  way, and an issue points at `troubleshooting/<page>#<anchor>`.
- **`concepts/`**: how a part works inside, for the reader who has to
  reason about it: how the app picks a way to play a file, why it never
  writes to a folder. Written when a task or a fix can't be followed
  without it, and not otherwise.

Each `.md` starts with front matter:

```markdown
---
title: Add a library
summary: Point Stream at a folder of films, shows or videos, and let it scan.
audience: admin
routes: ["/settings?tab=libraries"]
---
```

| Field | Meaning |
|---|---|
| `title` | Required. Sentence case. A task's title is the thing done. |
| `summary` | Required. One sentence, at most 200 characters. Search results and the agents' index show it in place of the page, so it says what the page answers. |
| `audience` | Who it's for: `member` (anyone who uses the app), `admin` (the app's own admins) or `operator` (whoever runs the server). Default `member`. It labels the page and orders results; it hides nothing. |
| `routes` | The app's screens the page explains, as paths. `*` at the end matches the rest of the path. A query in a pattern must be present with that value; others are ignored. In-app help opens on the page whose route matches where the person is, the longest match first. |

Pages link to each other with relative links (`[Add a library](tasks/add-a-library.md)`),
and to a screen of the app with its path (`[Settings › Libraries](/settings?tab=libraries)`),
which fog makes absolute against the app's host.

### Linking to fog's pages

A page links to another manual's page, fog's own above all, as
`fog-docs:<manual>/<page>`, with an anchor if it wants one:
`[household sign-in](fog-docs:fog/signin-contract)`,
`[a GPU](fog-docs:fog/lan-and-devices#a-device)`. `<manual>` is `fog` or an
app's name. Every door resolves it: the Docs page opens the page, and the
markdown gives its address. Without fog the page isn't there, and the link
is its words alone, so the sentence around it has to stand without it.

### Keys and values

A key to press and a value the app shows or takes (a state, a level, a
badge, an option) are written as a link with no address but its kind, and
drawn as a chip the size of the words around them:

```markdown
Press [⌘K](key:) to search. A proposal starts [Waiting for you](value:).
```

A key is `key:`, one chip per key or chord ([j](key:), [⇧⌘P](key:)); a
value is `value:`, in the words the screen uses. What a person clicks (a
button, a tab, a menu item) stays **bold**; code, a path or a field's name
stays `code`. Where chips aren't drawn, the words read on their own.

### Other apps

A manual names the other apps it works with in one place only: a page for
each, under `start/connections/` (Getting started › Connections), with an
opening page that lists them by what each is for. That page says what the
app gives this one, whose it is (each person's or the household's), how to
connect it on fog and without it, and what goes wrong with it in
particular: its tokens, its labels, its errors.

Every other page says what the connection is for ("your mail", "the
household's records"), never which app, and links the first mention to the
app's page. A household may run another app in that place, an app may be
renamed, and a page about filing shouldn't change when either happens;
only the connection's page does. The app's own screens are the exception:
a label that names an app is quoted as the screen says it, when a step
can't be followed without it.

## Troubleshooting

Each `##` heading is a symptom, said the way the person meets it: "A film
won't start", not "Playback initialisation failure". Under it, in this
order:

- **What it looks like**, if the heading doesn't say enough to recognise
  it.
- **Why**: the causes, most likely first.
- **Fix**: what to do about each, starting on the screen where it's done.

An entry's anchor is its heading in lowercase, apostrophes dropped, and
every other run of characters that aren't letters or digits made one `-`,
none at either end: "A film won't start" is `#a-film-wont-start`. An issue
or error code points at an entry by `troubleshooting#<anchor>`, so
renaming a heading breaks the link, and the check (below) says so.

## Error codes

An app whose errors carry codes says what each one means, as
`rustc --explain` does: the reader who sees one in a log, a toast or an
MCP result gets the explanation from the code alone.

```yaml
# manual/errors.yaml
errors:
  - code: library-unreadable
    title: Stream can't read a library's folder
    explanation: |
      The folder isn't there, or Stream isn't allowed to read it. Usually a
      network share that isn't mounted.
    doc: troubleshooting#a-library-is-empty-or-its-titles-say-theyre-missing
```

| Field | Meaning |
|---|---|
| `code` | Required. `^[a-z0-9][a-z0-9._-]{0,79}$`. Shown as `<app>/<code>`. An issue's `id` (docs/issues-contract.md) is a code: an app that reports issues documents each kind here, under the id's stable prefix. |
| `title` | Required. What happened, in a line. |
| `explanation` | Why, in sentences. |
| `doc` | The troubleshooting entry with the fix. |

Fog writes the codes as a page of the manual, `reference/errors`, one
section a code, so a code is found by searching for it. An issue the app
reports in the Inbox whose id is a code, or starts with one and a `-` or
`.` (`library-unreadable-movies`), says what the code means and links to
it. `fog explain stream/library-unreadable` prints it, given a code or an
issue's id. A code that isn't one, is there twice, has no title, or names a
`doc` that isn't a heading of the manual is a problem, said as the
manual's are.

## API examples

An app that declares an `openapi` document documents every route of its
API in it, and each operation's examples are real: what the app answered
when its own tests called it, not values made up from a schema. The app's
Help shows them (the request, the answers, "Try a request"), and so does
fog's `reference/api`, so a reader sees what a call really gives.

- **One docs household.** The tests that write the document run against
  one fictional household, the same for every operation, so the examples
  tell one story: the record a list answers is the one "get" answers. Its
  people, names and addresses are made up and only ever `.example` or
  `.test`: the examples are published. Nothing about the machine that ran
  the tests (its hostname, its user, its paths, a git SHA) reaches them.
- **Deterministic.** Its clock stands still and its ids come out the same
  on every run (from what is made and in what order, never the database's
  or a random draw), and every answer's order is stable (an order with a
  tiebreak). Writing the document twice gives the same document, so a
  stale or wandering one is caught.
- **Recorded, not written.** One hook writes each answer's body (failures
  too), a successful call's request body and its path and query values
  into the document as the operation's examples. No test writes an example
  by hand.
- **Every route.** Each route of the API is an operation in the document,
  or is named in a short list of what Help leaves out, each with its
  reason (a browser's passkey ceremony, an internal test bench). The list
  only shrinks.
- **Held by CI.** The app's CI fails when the document is stale, when a
  value changes between two runs, when a route is undocumented or when a
  documented answer has no recorded example.

The manual's own `api/` pages say what the document can't: how to get a
token, what a caller may see, and how to point an assistant at the app's
MCP server, its tools listed by what they answer.

Clerk is the worked example: `spec/support/docs_household.rb` and
`spec/support/docs_examples.rb` (rswag, run with `RSWAG_DRY_RUN=0`),
`bin/check-openapi`, `bin/rails docs:api_coverage`, and its manual's
`api/getting-access.md` and `api/ai-and-mcp.md`. An app on another stack
does the same with its own test framework.

## What fog derives

Never written in the manual, because fog writes it, for the app as it is
deployed and as it is now, under `reference/` in its manual:

- **`reference/running`**: where it's reached, what runs and how a deploy
  goes, where its data lives, its database, and its backups, with when the
  newest was made. From the spec.
- **`reference/environment`**: each variable it is given, and what set it:
  fog, sign-in, its database, a connection, or its spec. Never a value.
- **`reference/fog`**: what fog does for it, contract by contract, with
  its sign-in roles, and what it offers and uses of the other apps, with
  what is connected now.
- **`reference/api`**: the `openapi` document, rendered: every operation
  by tag, what it takes and answers, and the shapes it names.
- **`reference/errors`**: the `errors` file, a section a code (above).

Every app has these pages, whether it declares a manual or not, so every
app on the server is documented as far as fog knows it. `reference/` is
fog's: a page an app writes there is replaced. The live parts are written
again at most every 30 seconds.

`reference/api` and `reference/errors` are for everyone who may open the
app; the rest are for the operator, and a member neither reads nor finds
them in a search.

Not yet: the app's MCP tools and their descriptions, which fog would have
to ask the app's own server for.

## Where it's read

| Door | What it gives |
|---|---|
| Fog, `/docs` | Fog's own pages and every app's manual, under one search. |
| `fog docs`, `fog explain` | The same, in a terminal, with an admin token: `fog docs stream troubleshooting#a-film-wont-start`, `fog docs -q transcoder stream`, `fog explain stream/library-unreadable`. |
| MCP | `fog_docs_search`, `fog_docs_read` (a page, or one section of it, with the commit it was read from) and `fog_docs_report`. Fog's MCP instructions say where every manual's pages are, which is the same for every app. |
| Markdown | Every page at its path with `.md`, and `/docs/llms.txt` for the server: what to hand an agent from somewhere else. |
| In each app | fog-ui's help: a button in the sidebar's dock, and `?`, open a sheet beside the page on the page whose `routes` name the screen in view. |

An operator reads every manual; a member reads those of the apps fog lets
them open. An admin token and an MCP token read as the operator does.

### In-app help

The sheet frames `/docs-help/<app>?route=<screen>`: the page for that
screen, else the overview. fog never lets another site frame it, and this
page is the one exception, built so that nothing can be done through it:
fog renders it itself (no console in the frame), it runs no script and
sends no form, and only the app it belongs to may frame it. A link in it to
another page stays in the sheet, one to a screen of the app opens it in the
app, and the rest of the web opens in a tab.

An app shows help with fog-ui's `SidebarDock` `help={{ app, fogUrl }}`
(fog-ui's SIDEBAR.md): `app` is its name on fog (its sign-in client id),
`fogUrl` fog's address (its sign-in issuer).

### When a page is wrong

Anyone reading a page can say it is wrong: "Something's wrong with this
page" at its foot, or `fog_docs_report` for an agent. Either files an issue
of the app's in the Inbox, kind `docs-report`, saying who reported it, the
commit they read, and what they found. The same report about the same page
is the same issue, and one app's manual has at most 20 open at once. A
report stays until it is acknowledged: whoever keeps the app corrects the
page, or opens a Maintenance case for it.

## How good a manual is

A manual is graded, the way Home Assistant grades an integration, on what
can be checked from the repo alone. Fog grades it beside the manual (to the
operator, on the Docs page and the app's page, and in each deploy's log),
and `fog docs-check [-min LEVEL] [DIR]` grades it the same way in the app's
own CI, with no server: the same code, so the two never disagree.

- **Bronze**: declared; `overview.md`, a task and `troubleshooting.md`
  (or pages in `troubleshooting/`) exist; every page has front matter, a title and a summary of at most 200
  characters, and a known audience; every link between pages, and to an
  anchor, leads somewhere.
- **Silver**: bronze, and every task names the screens it explains
  (`routes`), so help can open on it; troubleshooting has entries; the
  errors file, if fog.yaml names one, is there and sound (every code a
  code, once, titled, its `doc` a heading of the manual); the API document,
  if it names one, is there and has paths.
- **Gold**: silver, and the prose keeps the house's writing rules (fog-ui
  `WRITING.md`) that can be checked: no "please", no "successfully", no
  exclamation marks, no "Note:" before what is worth saying. Code, inline
  or fenced, is left alone.

A manual under a level says what keeps it there. It is served whatever its
grade.

## Without fog

An app that can run without fog, an image someone runs with Docker, say,
still has its manual: the files in its repo, and its own help.

- **Help**: the app bundles its `manual/` into its frontend, and fog-ui's
  help sheet reads it in the browser when the app isn't on fog, opening on
  the page for the screen in view as fog does (fog-ui's SIDEBAR.md, "Help").
  On fog the sheet reads from fog instead, with the reference beside it.
- **What isn't there**: fog's reference (`reference/`), its search across
  apps, reports, and fog's own pages. A link to one of fog's pages is its
  words alone.
- **What the pages say**: a manual is written for both. A step that only
  fog makes possible says so, and says what to do without fog beside it,
  when there is a way:

  > **On fog**, connect Hook › Library on Stream's Integrations tab.
  > **Without fog**, set `HOOK_URL` and `HOOK_API_TOKEN` on Stream.

## Writing it

The rules in fog-ui's `WRITING.md` hold here too. In a manual, also:

- **Say when it's fog's.** "On fog, …", and the way without fog beside it
  (above).

- **Say where.** Every step starts from a screen, named as the app names
  it: "Settings › Libraries", "the Playback page".
- **Say who can.** A step only an admin can take says so.
- **Say what can't be undone**, before the step that does it.
- **Name the other apps.** "Connect Glass on Stream's Integrations tab in
  fog", not "connect your observability provider".
- **No secret values, ever**, in examples or anywhere else.
- **Keep code out of it.** Class names and file paths are for the
  developers' docs. The manual names what a person can see.

## Versioning

This page freezes fog-docs/1. Fog may read more fields and add more
doors; a manual written to this page keeps working. A change that would
break one is fog-docs/2.
