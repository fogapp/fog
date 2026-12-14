# First-run setup

What a new fog asks, and what it does with the answers. The browser's half is
`frontend/src/pages/setup/`; the server's is `internal/server/setup_guide.go`.

It is one question to a screen, and the page never scrolls. The screens:

| Screen | Asks | Does |
|---|---|---|
| Name, Account | What to call the server; who runs it | `POST /api/setup` makes the account, once |
| Look | Light or dark, and a palette | Kept by this browser, like Settings › Appearance |
| Domain | A domain and a Cloudflare token | Checks both, writes the DNS record, then starts the proxy behind the next screens |
| Uses | How will you use Fog? | Installs the apps of each pack chosen ([packs.yaml](catalog-contract.md#packsyaml)) |
| Extras | AI, developer tools | Installs those too, with a provider's key if one is given |
| Recovery | Nothing: it makes up a passphrase to save | Seals the recovery kit with it |
| Offsite | Where backups go | Adds an offsite target; on Backblaze it makes the bucket and key itself |
| Passkey | | Makes the operator's first [passkey](#the-passkey), at fog's own address |
| Ready | | Lists what is left for a person to do |

A machine without Docker is offered it before the first screen that needs it.
A fog whose catalogs have no packs skips Uses and Extras.

## Without a domain

Nobody is made to have a domain: a new one can take Cloudflare hours to
activate, and it must be a whole zone. But leaving the Domain screen without one
says what that costs first. Passkey isn't shown, since there is no address to make
one for, and apps keep their own sign-in. An app that has none, or whose passkeys
need an https address, can't be installed until there is a domain: its catalog
names it under [needsDomain](catalog-contract.md#packsyaml), and a use that
includes it says "Needs a domain". The last screen lists adding one.

## Where it has got to

The name and account come first, and nothing is kept until there is an
account. From then on the `setup_guide` setting holds the screen reached and
what was chosen, so a closed tab or another browser picks up where it was. The
USB installer and a headless install ask for the account themselves, so the
first sign-in after one opens the guide at Look. It never holds a key or a
passphrase.

`GET /api/setup/status` answers `guide: true` while it is unfinished, and an
operator who opens fog's front page gets the guide. Other pages answer as
usual: an app opened from the last screen signs in through them. Finishing
deletes the setting, and the guide can't be opened again. A fog set up before
there was a guide has no such setting and never sees it.

## The passkey

Apps sign people in through fog, and some
[ask for a passkey](signin-contract.md#asking-for-a-passkey). Those take a
password from someone who has none, so this can be skipped. A browser makes one only at the address it is for, `https://fog.<domain>`, and
setup starts at whatever address the machine has. So this comes late, when the
certificate has usually been issued, and the screen waits for it if not.

`POST /api/setup/guide/move` answers a link to `/api/setup/continue` at fog's own
address, good once and for two minutes. Following it signs the browser in there
as it was, with the same proof of who they are and no newer, and opens the guide
where it was. The look chosen goes along after the link's `#`, since each address
keeps its own.

Adding a passkey takes a session proven within ten minutes, and setup takes
longer. So the operator's **first** passkey, while the guide is open, may stand
on a sign-in up to two hours old. After that, or for a second one, fog asks for
the password again, as anywhere else. A link followed after the guide has
finished signs nobody in.

Skipping it leaves a reminder on the last screen.

## Installing

`POST /api/setup/guide/install` takes the packs chosen and how to install each
app. The server works out which apps those are and in what order, creates the
ones that aren't there yet, and queues their deploys in the `setup_job`
setting. It is asked twice, after Uses and after Extras, so the first apps are
going in while the rest is being answered. An app from a catalog that isn't
fog's own is created held for review, as it is from the app store.

`Server.SetupLoop` deploys them one at a time. One that fails is left for its
own page to explain, and the next is tried. A deploy fogd was stopped in the
middle of runs again when it is back.

## Connecting

Then it connects each app to the others that were chosen, by what each one's
`fog.yaml` [wants](integrations-contract.md#wants). Most apps refuse to make a
credential until someone has signed in to them, so fog tries again every
minute for a day, then every ten, and after a month leaves the rest to each
app's Integrations tab. It never:

- connects an offer that asks for a person's approval (`consent`),
- replaces a value someone set by hand, or
- connects an app that setup didn't install.
