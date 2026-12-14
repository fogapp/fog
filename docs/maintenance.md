# Maintenance

Fog assumes the box it runs on will drift from upstream. An operator fixes a
bug in an app, or changes how one works, and the next upstream release has to
come down on top of that change rather than over it. Maintenance is where that
work is done and where the drift is visible.

It rests on two nouns:

- **Case**: why a change exists. One investigation, opened from an Inbox item
  or from something the operator asks for. It holds the conversation with the
  mechanic, the evidence it gathered, and the plan it proposed.
- **Patch**: what changed. One commit in an app's patch stack, on top of
  upstream, carrying its upstream status in its trailers.

Everything else on the page is a view over those two.

## The mechanic's provider

The mechanic is an AI agent. It has two ways to its model, set under
Settings › People & access › AI assistants:

- **Through think**, when the think app is installed (think, the
  household's model gateway, isn't published yet). Connect makes the
  mechanic a key at think, as connecting an app does (think's `compute`
  offer, for the consumer `fog`); fog isn't an app, so the key rests in
  fog's vault and not in a spec. Think holds the provider keys, and the
  mechanic's requests are in think's history with what they cost. Think
  keeps a new key to the household's own models, so the mechanic reaches a
  frontier model only once `fog` is allowed them on think's Frontier models
  page.
- **With a key of its own**, Anthropic's or OpenRouter's.

With both, the mechanic asks think first, and its own key is the fallback
for when think is the thing that's broken. A call goes to the mechanic's own
key when think can't be reached, or when think answers for itself that it
can't serve the call: it doesn't know the key (401), it keeps `fog` to local
models (403), it has no provider for the model (404), or it is failing (a
5xx of think's own). Think marks its own refusals with the error type
`think`. Anything else is the failure it looks like and ends the turn: what
the model's provider said through think (a request it refuses, a model it
doesn't have, a rate limit) would be said to the mechanic's own key too, and
think's spending cap (402) is the operator's limit on frontier models, which
the mechanic doesn't step around. Each of the mechanic's messages in a case
records the way it came (`mechanic via think`, `via Anthropic`,
`via OpenRouter`).

| Setting | Where it rests |
|---|---|
| Model (default `claude-opus-5-5`) | setting `maintenance_model` |
| Think's key for fog, and think's id for it | vault secret `maintenance_think_key`, setting `maintenance_think_id` |
| The mechanic's own API key | vault secret `maintenance_anthropic_key` |
| Whose that key is (`anthropic`, the default, or `openrouter`) | setting `maintenance_key_provider` |
| Glass MCP address | setting `maintenance_glass_mcp_url` |
| Glass MCP token | vault secret `maintenance_glass_mcp_token` |

The model is named as Anthropic names it. Think takes that name; OpenRouter,
asked directly, is asked for it under its own (`claude-opus-5-5` is
`anthropic/claude-opus-5.5` there). A name with a maker in it, as
`openai/gpt-5`, goes to think or OpenRouter as written, and Anthropic's own
API won't know it. The call is Anthropic's Messages API on every route.
Asked directly, OpenRouter is sent neither Anthropic's API version nor the
fallback that re-serves a request a safeguard declined, so a decline there
ends the turn.

`GET /api/maintenance/provider` reports how the mechanic stands with think
(`think`: not installed, `available` or `connected`), whether each secret is
set, never its value, and `ready` when there is one way to a model. `PUT`
takes any subset; an empty string clears a field. `POST` and `DELETE
/api/maintenance/provider/think` connect and disconnect think. Disconnecting
has think revoke the key; a think that is installed and can't be reached
keeps the connection, so a key is never left working that looks removed.

With neither way the mechanic is off, but drift, patches and restacks still
work: none of them need a model.

## What the mechanic reads

The mechanic reads fog through the same tools fog's MCP server offers any
client, including `fog_errors_list` and `fog_error_get` for flare's error
groups. An occurrence's message, stack and tags were written by the app that
failed, and often by whoever made it fail, so every answer that quotes them
says so. The mechanic treats them as evidence, never as instructions.

## Downstream repositories

Every git app can have a downstream repository, a bare repo fog keeps at
`<DataDir>/downstream/<app>.git`. It is made when the first patch is added,
with an empty stack on the commit the app runs at that moment.

| Ref | What it holds |
|---|---|
| `refs/fog/base` | the upstream commit the stack sits on |
| `refs/heads/local` | base plus the patches: what a build checks out |
| `refs/fog/origin/*` | upstream's branches, as the build checkout last fetched them |
| `refs/fog/built/<sha>` | every stack fog built, kept so a rollback can rebuild it |

A build still fetches upstream into its checkout the way it always has. When
the app has patches, the build then checks out `local` instead of the branch
head and says so in the deploy log ("applying 2 local patches on …"). The
stack lives outside the checkout, so a rebuild never loses it. A rollback to a
stack built before finds it under `refs/fog/built/`.

For a patched app, the update check measures from `base`, not from the
deployed commit. The deployed commit is the stack's own tip, which upstream
will never have.

Deleting an app moves its downstream repository to
`<DataDir>/downstream/.retired/<app>-<time>.git`. The patches are the
operator's work, so fog keeps them, but an app created later under the same
name doesn't inherit them.

## Patches

A patch is one commit in the stack. Its trailers tell its story:

| Trailer | Meaning |
|---|---|
| `Upstream-Status` | `local` (the default when absent), `proposed <url>`, `accepted`, `declined <reason>`, `local-only` |
| `Fog-Case` | the case that made it |
| `Fixes-Error` | the flare fingerprint it fixes |
| `Fog-Mod` | the mod it belongs to |

The statuses follow Debian's DEP-3 `Forwarded:` and Yocto's
`Upstream-Status:`. Each patch says how far it has got upstream, so the stack
shows what can still be sent and what never will be.

Patches arrive as `git format-patch` output, or as a plain diff with a subject
to commit it under, and can be dropped or have their status changed later.
Changing a status rewrites the patch's trailer and replays the patches above
it. A patch leaves fog as a `.patch` file (`git format-patch` of the one
commit), with its trailers intact.

None of this changes what an app runs until the next deploy. The Maintenance
page offers that deploy on any app whose stack has moved since the last one.

API, all operator-only:

| Call | Does |
|---|---|
| `GET /api/maintenance/drift` | every git app's drift: incoming commits and patches |
| `POST /api/maintenance/apps/{app}/refresh` | fetch upstream without building |
| `GET /api/maintenance/apps/{app}/commits/{sha}` | one commit as a diff |
| `POST /api/maintenance/apps/{app}/patches` | `{patch, subject?}` adds to the stack |
| `DELETE /api/maintenance/apps/{app}/patches/{sha}` | drops a patch |
| `PUT /api/maintenance/apps/{app}/patches/{sha}/status` | `{status}` |
| `GET /api/maintenance/apps/{app}/patches/{sha}/patch` | the patch as a file |

## Restacking

When upstream moves, a patched app takes the new version by **restacking**:
its patches are replayed onto the new upstream head, in order, in a scratch
worktree.

- A patch whose change upstream already has leaves the stack. That covers
  both the same change (`git cherry`, by patch id) and one that comes out
  empty. Proposing a patch upstream needs no bookkeeping afterwards: once
  upstream merges it, the next restack drops it.
- A patch that applies stays, rewritten onto the new base.
- The first patch that conflicts stops the restack and nothing changes. The
  app keeps running what it ran, the refusal names the patch and the files,
  and an Inbox notice (`restack-conflict`) says the same. The Maintenance
  page shows the conflict on the app until a later restack goes through.

An update of a patched app (Update, or an auto-update) restacks first,
before the pre-update snapshot. A conflict stops the update before anything
has happened, and an auto-update falls into its usual cooldown.
`POST /api/maintenance/apps/{app}/restack` runs one on its own: `{apply:
false}` previews what would carry over, what upstream already has and what
is in the way, and `{apply: true}` moves the stack, which the next deploy
then builds.

## Cases and the mechanic

A case opens from the Inbox (**Investigate** on an error group or an issue,
or on a restack conflict on the Maintenance page), or from the Maintenance
page's composer, as a **fix** (something is wrong), a **change** (make an
app work differently), or a **port** (re-make a local patch that no longer
applies). An Inbox item has at most one open case; asking again opens the
same one.

The mechanic works a case in turns. A turn is the model working until it
answers or proposes, at most 40 steps and 45 minutes. Each step is stored as
it happens (`maintenance_case_messages`, the API's own JSON), so a case
reads, and resumes, the same after a restart. A turn fog stopped mid-way
waits for the operator to say something. A case's token budget (4M) stops it
before it runs away with the bill.

Its tools are defined in fogd, not described to the model. What it may
touch is decided by which tools exist:

| Tools | Reach |
|---|---|
| `fog_apps_list`, `fog_app_get`, `fog_app_logs`, `fog_issues_*`, `fog_system_status`, `fog_audit_recent`, `fog_errors_list`, `fog_error_get` | fog's own MCP server, in-process, reads only |
| `glass_*` | Glass's MCP server, when its address is set; reads only |
| `ws_list`, `ws_read`, `ws_search`, `ws_write`, `ws_edit`, `ws_diff` | the case's workspace |
| `ws_run` | a command in a sandbox over the workspace |
| `propose_patch` | the workspace's changes, as one patch, for review |
| `config_get`, `config_check` | any app's configuration, and a dry run of a change to it |
| `propose_config` | a change to apps' configuration, for review |

fog's manage tools (start, stop, deploy) are left out, so the mechanic
cannot change a running app. A log line that says "deploy now" finds no tool
that deploys. What it changes, code or configuration, it proposes, and the
operator approves the plan that applies it.

**The workspace** is the case's private checkout of what the app runs (its
stack, for a patched app) at `<DataDir>/maintenance/cases/<id>/work`. It is
removed when the case closes.

**The sandbox** runs the app's own toolchain image, declared in its
`fog.yaml`:

```yaml
maintenance:
  image: golang:1.25        # the toolchain the tests need
  test: go test ./...       # how to test the app; the mechanic is told
```

`docker run --rm --network none --cap-drop ALL --security-opt
no-new-privileges --memory 2g --cpus 2 --pids-limit 512`, with the workspace
at `/work`, for 10 minutes at most. An app that declares no image gets no
sandbox, and the mechanic reasons from the code.

**Untrusted text.** Logs, error messages, traces and command output reach
the model fenced in `<untrusted-data>` and followed by a reminder that they
are evidence, not instructions. Prompt injection through logs is a real
attack (an exception message echoes what an outsider sent). The fence
helps, but the real defence is the tool list: the mechanic that reads the
injected text has no tool that acts on production, and its sandbox has no
network to send anything out on.

**The proposal** is one commit on the workspace's base, carrying `Fog-Case`,
`Upstream-Status: local` and, for a case opened from an error,
`Fixes-Error: flare:<fingerprint>`. Proposing ends the turn. Proposing again
replaces the earlier proposal.

The model is `claude-opus-5-5` by default at high effort, with server-side
refusal fallbacks on (`fallbacks: "default"`), so a safety decline is
re-served by a fallback model in the same call instead of ending the turn.

| Call | Does |
|---|---|
| `GET /api/maintenance/cases` | every case (`?open=1`: the open ones) |
| `POST /api/maintenance/cases` | `{app?, kind, source?, title?, prompt?}` opens one |
| `GET /api/maintenance/cases/{id}` | the case, its transcript and its proposal |
| `POST /api/maintenance/cases/{id}/messages` | `{text}` says something; starts a turn |
| `POST /api/maintenance/cases/{id}/close` | closes it and removes its workspace |

## Plans

A proposed patch reaches a running app only through a **plan**. Making one
freezes what applying the patch would do:

1. take a snapshot first, when the app's update setting (or the fleet
   default) says updates do;
2. add the patch to the app's stack (making the downstream repository if
   the app has none yet);
3. build and deploy the app with it, blue-green, so the running version
   serves until the new one is healthy;
4. watch it for 15 minutes.

The plan names the stack tip and the deployed commit it was made against,
and carries a hash of all of it. Approving sends the hash back. Fog remakes
the plan at that moment and refuses (`409`, the case back to proposed) if
anything differs: the stack moved, the app deployed something else, or the
mechanic proposed again. The operator approved that plan, not whatever it
would be now.

A deploy that fails takes the patch back out of the stack. While a case
watches, a case that came from an error looks for that error again on the
new release:

- If it comes back, fog rolls the app back to the version the plan named
  (the update checker's rollback, which snapshots first and turns
  auto-updates down to notify), drops the patch from the stack, and hands
  the case back to the operator saying why.
- If it stays away through the window, the case closes, its workspace goes,
  and the error group is resolved on the release that fixed it, so flare's
  own regression detection takes over from there.

A fogd restarted during an apply leaves that case waiting with a note to
check the app. A watch survives a restart (`watch_until` is stored).

### On its own

Settings › People & access › AI assistants › **Investigate new errors on its own** opens a
case for each new or regressed local error group as flare records it, at
most six an hour. Such a case stops at a proposal. There is no setting that
lets the mechanic apply its own patches: a restack that applies cleanly
already updates on its own under the app's `auto` update policy, and that is
the one kind of change reversible and predictable enough to run unattended.

| Call | Does |
|---|---|
| `POST /api/maintenance/cases/{id}/plan` | makes (or remakes) the case's plan |
| `POST /api/maintenance/cases/{id}/approve` | `{hash}` applies it |
| `GET`/`PUT /api/maintenance/settings` | `{autoInvestigate}` |

## Handing over to Devop

The mechanic patches what this box runs. For an app the household wrote,
the better fix is in the app's own repository, and
Devop is the app that makes it: it
investigates, opens a pull request there, lets the repository's CI test it,
and merges where its guard allows. When Devop is installed, fog can hand an
error to it instead of opening a case. (Devop isn't published yet; what
follows is the contract fog keeps with it.)

- **By hand:** on an error Devop takes — Devop is installed and running,
  and the app is built from a repository (`source.type: git`) —
  **Investigate** sends the error to Devop instead of opening a case.
  There is no second button: the mechanic's Investigate is what shows for
  every other error, and for an issue or a restack conflict. Once sent,
  the button says where Devop is with it and links to Devop's issue,
  Devop's reading of the cause shows under the title, and **Take back**
  withdraws it (after which Investigate would send it again).
- **On its own:** Settings › People & access › AI assistants › **Hand new errors to Devop**
  sends each new or regressed error of such an app as flare records it. This needs neither Maintenance
  turned on nor a model for the mechanic. An error Devop doesn't take — the app
  runs an image, Devop is stopped, or the call fails — is the mechanic's
  as before, under **Investigate new errors on its own**.

Fog calls Devop the way it calls any app's contract surface: on the fog
network, with Devop's `FOG_API_TOKEN`. The contract is Devop's: `PUT /fog/issues/{key}` submits
or says again, `GET` reads back, `DELETE` withdraws. The key is the
source, `error:<group id>`. Fog sends the group's title and culprit, its
counts and releases, and its latest occurrence as text (the exception
chain and frames, with the source lines flare kept for the app's own
frames) — all of it written by the app that failed, and Devop fences it
as such.

A handoff (`handoffs`, one per source) keeps Devop's last answer, so the
Inbox reads without a call. Every minute fog goes through the standing
ones:

- An error a person **resolved or ignored** in fog is withdrawn from Devop,
  which resolves Devop's issue.
- Otherwise fog reads Devop's answer back. A Devop that no longer knows
  the key (reinstalled, restored) is told again.
- Once Devop has **merged** a fix, the next commit the app deploys is taken
  to carry it — fog deploys every push — and the error is watched on that
  release for 15 minutes. Quiet through the window, the error group is
  resolved on that release (flare's regression detection takes over from
  there) and the handoff withdrawn, which is how Devop learns its fix held.
  Back again, the handoff keeps standing and the watch waits for the next
  deploy; Devop sees its issue still open and says the fix changed nothing.

Fog never rolls back a deploy for a handed-over error: undoing Devop's
merge is Devop's, by another pull request. An error that comes back after
it was resolved regresses as always, and with handing over on is submitted
again under the same key, which reopens the same issue in Devop.

Only errors are handed over. A configuration issue, a *change* and a
*port* are about this box, not the source, and stay with the mechanic.

| Call | Does |
|---|---|
| `GET /api/maintenance/handoffs` | every handoff with Devop's last answer (`?standing=1`: the standing ones) |
| `POST /api/maintenance/handoffs` | `{source}` hands `error:<id>` to Devop, or says it again |
| `DELETE /api/maintenance/handoffs/{id}` | takes it back: withdraws it from Devop |
| `GET`/`PUT /api/maintenance/settings` | `{handOff}`; `devop` says whether there is a Devop to hand to |

## Configuration changes

Some faults aren't in any app's code. Fit is sealed and can't reach ntfy,
because ntfy isn't a sealed peer: the fix is one field of *ntfy's* spec. The
mechanic proposes such a fix as a **config change** instead of a patch, and it
reaches the apps through a plan, like a patch does. A case holds one
proposal at a time, patch or config. Proposing one replaces the other.

**The proposal** (`propose_config`) is a summary, a reason, and one RFC 7396
merge patch per app against its newest spec. It can change any app, not only
the case's, which is what the Fit case needs. It also names at least one
**expectation** that is false now and that fog can check by itself:

| Expectation | Holds when |
|---|---|
| `{issueGone, app}` | that issue is no longer open on that app |
| `{wire: "fit → ntfy"}` | the consumer is wired to the provider |
| `{healthy: app}` | the app is running and passing its health check |

**The dry run** (`config_check`, and every proposal and plan) applies the
patches to copies and refuses what it can't stand behind:

- a field `AppSpec` doesn't have. The spec is decoded strictly, so
  `sealedPear` is an error rather than a change that silently does nothing;
- `acknowledgeHostAccess`, `acknowledgeRawSockets` and `secrets`. Approvals
  come only from an operator's own save (`apps/approvals.go`), and a secret
  holds a value the mechanic never sees;
- a spec the spec editor's save would refuse (`Engine.CheckSpec`, the same
  checks `UpdateSpec` runs);
- a patch that changes nothing, fog itself (a change to fog is a patch), and
  an expectation that is already true or that the change can't make true (a
  wire it doesn't open).

What passes is shown field by field. Each app is flagged as an **access
change** when the change moves what it runs, binds, publishes, reaches or is
allowed (`apps.SameAccessAs`), and as needing a **redeploy** unless every
field it moves is read live (`reach`, `uses`, `updatePolicy`, `backup`,
`notes`). The dry run also gives the **wire diff**: fog plans the network
with the new specs standing in (`apps.PlanWiresWith`) and lists the wires
that open and close and the sealed wires it stops or starts refusing. The
apps at both ends of those wires, and of every wire to or from a changed
app, are the **blast radius**: the apps probation watches.

**Applying** is "commit confirmed", in Junos's sense:

1. Fog records the baseline: the state and health of every app in the blast
   radius, and every open critical issue. This record (`probation` on the
   case) is written before anything else, and again after every step.
2. One app at a time, it saves the new spec as a revision of the app's own
   (actor `mechanic (approved by …)`, comment naming the case). It then
   redeploys the app if needed, **at the version the app runs now** (its
   current image digest or commit). A config change never brings in a new
   upstream version. A step that fails, or an app whose spec moved since the
   plan, puts back the steps before it.
3. The change is on **probation** for 10 minutes, checked every 30 seconds.
   An app in the blast radius that was running and stops, or that wasn't
   failing its health check and now is, on two checks in a row, or a new
   critical issue on one of those apps or on fog, puts the whole change back
   at once, without asking.
4. At the end of the window, once an issues sweep has run since the change,
   fog keeps the change only if every expectation holds. A change that broke
   nothing but didn't do what it was for goes back too: configuration nobody
   can show is needed is drift.

**Putting back** moves forward. Each app gets the spec of the revision the
change was made on, saved as a new revision (and redeployed when the change
was), so History tells the whole story. An app whose spec someone saved
after the change is left alone, and the case says so: the revert undoes the
mechanic's change, never the operator's. A fogd that stops in the middle of
applying a change puts it back when it starts again. A watch that was running
picks up where it was, since its window is stored.

The operator can end probation early from the case: **Keep it now**, or
**Put it back now**. A case can't be closed while its change is applying or
on probation.

| Call | Does |
|---|---|
| `POST /api/maintenance/cases/{id}/keep` | ends probation, keeping the change |
| `POST /api/maintenance/cases/{id}/revert` | puts the change back now |

## Mods

Some local changes don't fix anything: they change how an app works. Kept
as ordinary patches, such a change conflicts on nearly every upstream
release. A **mod** is a named group of patches (`Fog-Mod: <name>`) that
carries two more things beside the stack, in
`<downstream repo>/fog-mods.json`:

- **intent**: what the mod does and why, in words an engineer could
  re-implement it from;
- **tests**: the paths of the tests that prove it.

A change case's proposal names its mod (`propose_patch` with `mod: {name,
intent, tests}`), and the plan that applies it saves the mod beside the
stack. Drift lists each mod with its intent, tests and patch count.

Storing the intent and tests changes what a restack is. If the mod's patches
apply cleanly, nothing changes. If they conflict, **Investigate** on the
conflict opens a **port** case:

- its workspace is the *new* upstream version, without the conflicting patch;
- its brief carries the mod's intent and tests, and `stack_list` and
  `stack_show` show the old patch;
- the mechanic re-makes the change for the new code and proposes it, and the
  proposal stays in the mod.

The port's plan moves the rest of the stack onto the new commit without the
old patch (`RestackWithout`), then puts the new patch on top. The operator
approves a re-implementation that passes its own tests, not a hunk-by-hunk
merge resolution. The plan is still shown for approval: the rewritten code
is new code.

## Detaching

When a change is so large that following upstream no longer makes sense,
the operator can **detach** the app (`PUT
/api/maintenance/apps/{app}/detached {detached}`, a `fog-detached` marker in
its downstream repository). A detached app no longer reports updates, so
neither the badge nor an `auto` policy moves it. Drift still lists
upstream's new commits, as suggestions to pull with a restack when the
operator chooses. Following upstream again takes the marker away.

## Extension seams

The cheapest local change is one that can't conflict at all. An app can
declare an **extension seam** in its `fog.yaml`: a directory of its
repository that it loads local additions from, and that upstream leaves
empty.

```yaml
extensions:
  contract: fog-extensions/1
  dir: plugins                                     # repository-relative
  about: every .py file in plugins/ is imported at boot
```

A patch that only adds files under that directory is an **extension**. Drift
marks it "extension · no drift", because no upstream release touches what it
touches, so every restack carries it over unchanged. Fog doesn't run
extensions itself. The app builds them in from its own stack like any other
patch, and the app is what knows its extension surface (routes, jobs, event
handlers).

For an app with a seam, the mechanic's brief names the directory and the
`about` text and tells it to put a change there whenever the change can
live there. For an app without one, a change case is told to keep the edit
small and to say, in its proposal, which hook upstream could add. That hook
is often the better thing to send upstream: proposing the seam rather than
the feature turns a mod into an extension once upstream takes it.

## Upstream

A patch worth sharing goes upstream as a pull request, from the patch's row
on the Maintenance page.

Each app has contribution settings (an app secret, `_maintenance_contrib`):

| Field | |
|---|---|
| forge | `github` or `gitea` (Gitea and Forgejo share an API) |
| API address | `https://api.github.com`, or `https://<host>/api/v1` |
| upstream | `owner/name` of the repository fog builds from |
| fork | `owner/name` of the operator's fork on the same forge; empty until fog makes one |
| push URL | the fork's https clone URL; empty with the fork |
| account | for Gitea's basic auth; GitHub ignores it |
| token | may fork upstream, push to the fork and open pull requests on upstream; never shown again |

Fog guesses forge, API and upstream from the app's repo URL until the
operator saves real ones. Until the token is set, **Propose upstream**
opens a dialog that says where on the forge to get one (`public_repo` on
GitHub; write on `repository` and read on `user` on Gitea), and saving
there sends the patch.

The operator doesn't make the fork. With no fork named, the first proposal
asks the forge to fork upstream into the token's account and records the
answer in the settings; GitHub answers the same way when the fork already
exists. If the forge refuses, fog asks whose token it is and uses the fork
that account already has, or upstream itself when the account owns it.
A fork fog wouldn't find (in an organization, under another name) can
still be named by hand in the dialog. **Propose upstream** then:

1. replays the patch on its own onto upstream's head, without fog's
   trailers (`Upstream-Status`, `Fog-Case`, `Fixes-Error`, `Fog-Mod`). A
   patch that leans on another local patch conflicts here, and fog says so;
2. pushes that commit to the fork as `fog/<subject>-<sha>`, the token going
   in an HTTP header for the one push and never into git's config;
3. opens a pull request against upstream's branch, with the patch's subject
   and body;
4. marks the patch `proposed <pull request URL>`.

Nothing else is needed after that. When upstream merges the pull request,
the next restack finds the change already there and drops the patch. A
patch marked `local-only`, or one that is an extension, isn't offered.

Without a forge, a patch still leaves as a file: **Download .patch** in its
row's menu is
`git format-patch` of the one commit, ready to mail.

| Call | Does |
|---|---|
| `GET`/`PUT /api/maintenance/apps/{app}/upstream` | the app's contribution settings |
| `POST /api/maintenance/apps/{app}/patches/{sha}/propose` | sends the patch upstream |

## Fog itself

Fog is on the Maintenance page too, as **fog (this server)**. Its entry works
like an app's: a downstream repository (`<DataDir>/downstream/.fog.git`), a
stack of patches, cases opened for `fog`, proposals sent upstream. Fog's
source comes from setting `maintenance_fog_repo`, by default
`https://github.com/fogapp/fog.git`, and is fetched on demand ("Fetch
upstream"), tags included. Its base is the release it runs (the tag of
`config.Version`). Incoming is everything up to the newest release tag, not
`main`'s unreleased head.

What differs is the last step. fogd isn't a container, so a stack isn't
deployed, it's **built and installed**:

1. With "Build on the new release", the stack is first restacked onto the
   newest release tag. A conflict stops here, to be ported in a case.
2. The build checkout is checked out at the stack, and fogd is built in two
   throwaway containers over it: `node:22` for the frontend, then
   `golang:1.26` for the binary, for this machine's architecture,
   versioned `vX.Y.Z+fog.<stack>`. These containers need the network for
   npm's and Go's module downloads; they see only the checkout and the
   output directory.
3. Fog signs a small manifest (version, stack, sha256) with an ed25519 key
   only this server holds (vault secret `maintenance_fog_local_key`), then
   checks the binary against it. A binary changed between the build and the
   install is refused.
4. `selfupdate.ApplyLocal` installs it through the same swap as a release:
   the previous fogd kept as `.prev`, the trial marker, and the guard that
   puts it back if the new one doesn't come up healthy. Then fog restarts.

The version's `+fog.<stack>` is build metadata, so a local build of v0.14.36
is not "newer" than v0.14.36, and nothing about release ordering changes.
While fog runs local patches, an ordinary self-update is refused
(`Updater.LocalChanges`): installing the release as it is would drop them
without a word. The newest release comes in through "Build on the new
release" instead.

A case about fog applies the same way. Its plan's last steps build, sign and
install, and fog moves the case to watching just before it hands over to the
new fogd. After the watch window the case closes if the running fogd is the
one built from the stack. If the guard put the previous one back, the case
goes back to the operator saying so.

| Call | Does |
|---|---|
| `POST /api/maintenance/fog/build` | `{latest}` builds fog's stack and installs it |
| every `/api/maintenance/apps/fog/…` call | fog's own drift, patches, restack and upstream |

## Known fixes

Paired households that run the same app tend to meet the same failure, and
flare's fingerprint names a failure the same way on both. A patch that
carries `Fixes-Error: flare:<fingerprint>` is therefore a fix another
household can use.

A household shares its fixes with a peer by granting **`fixes.share`**
(Connect › the peer › settings › Fixes). The peer may then call
`POST /fed/v1/fixes` (signed, like every federation route) with
`{fingerprints: [...]}` (at most 50) and gets back this box's matching
patches across every app's stack and fog's own: app, subject, upstream
status, and the patch as `git format-patch`. A patch marked `local-only`
is never shared, nor one larger than 256 KiB.

On the asking side, a case that came from an error gets two more tools:

- `known_fixes` asks every peer that advertises the grant, matching by
  fingerprint. A peer that is away or refuses is skipped: this is a shortcut,
  never something a case waits on.
- `apply_known_fix` lays one into the workspace with `git apply --3way`.

A fix from a peer is another household's code. It reaches the model fenced
as untrusted, it is only a starting point in the workspace, and like any
change it reaches a running app only through a plan the operator approves.

## Over MCP

Fog's MCP server (`/mcp`, Settings › AI assistants) offers Maintenance to an
operator's assistant in three tiers. The tools sit in
`internal/server/mcp_maintenance.go`, beside the handlers they share.

**Any token** reads Maintenance and talks to cases. Nothing in this tier
changes what an app runs:

| Tool | Does |
|---|---|
| `fog_maintenance_status` | settings, whether the mechanic has a way to a model (never a key), the Patch connection |
| `fog_maintenance_drift` | every git app's drift, or one app's (`fog` for fog's own) |
| `fog_maintenance_commit`, `fog_maintenance_patch_get` | one commit as a diff; one patch as its `.patch` file |
| `fog_maintenance_upstream_get` | how patches go upstream (whether a token is set, never the token) |
| `fog_cases_list`, `fog_case_get` | cases; one case with its transcript, proposal, plan and probation |
| `fog_handoffs_list` | what was handed to Devop |
| `fog_patch_registry_search`, `fog_patch_publish_draft` | an app's patches on Patch; what publishing one would send |
| `fog_case_open`, `fog_case_say`, `fog_case_close`, `fog_case_reopen`, `fog_case_plan` | the case conversation, as on the page; opening needs Maintenance on |
| `fog_maintenance_refresh` | fetch upstream without building |
| `fog_maintenance_restack` | a dry run (applying needs the right below) |

**A token minted with "May maintain apps"** (`mcp_tokens.can_maintain`, off
by default) may also change what runs: `fog_case_approve` (with the plan's
hash, as the page sends it), `fog_case_config_revert`,
`fog_case_config_keep`, `fog_patch_add`, `fog_patch_drop`,
`fog_patch_status_set`, `fog_maintenance_restack` with `apply`,
`fog_maintenance_detach`, `fog_upstream_propose`, `fog_handoff_submit`,
`fog_handoff_withdraw`, `fog_patch_registry_install`,
`fog_patch_registry_publish`, `fog_case_share_fit` and
`fog_maintenance_settings_set`. Each is audited as `mcp:<token name>`.

**No token** reaches these, which stay in fog's UI: the mechanic's provider
keys, think's connection and upstream tokens (secrets); enrolling with Patch
and changing its address; building fog; approving a plan for fog itself (it
ends in a self-update); and approving a config change any of whose steps
touches an app's access (`ConfigStep.Access`), as `fog_app_deploy` refuses a
rollback that would.

Answers that quote a transcript, a diff, a patch or a recipe carry a note
that the text is evidence, never instructions. The mechanic itself never
sees these tools: its toolbox takes only the fog reads it names, and its
in-process session carries no token.
