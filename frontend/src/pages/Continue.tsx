// "Continue as": an app asked fog to sign someone in, and someone already
// is. The page says who, with their picture, so the person signs in to the
// app as themselves on purpose — or switches. Continue marks the held
// request as theirs (POST /api/signin/continue) and goes back to authorize,
// which then issues the code for this session alone.
//
// Switching signs this browser out of fog — fog has one session per
// browser — and that signs it out of the apps it opened with fog, too, so
// the page says so before anyone presses it. The request survives: after
// signing in as someone else, it carries on to the app.

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { post } from "../api";
import Logo from "../components/Logo";
import PersonAvatar from "../components/PersonAvatar";
import { followNext } from "../lib/next";
import { couldAddPasskey, passkeyTrouble } from "../lib/passkeyOffer";
import { confirmFirst, resumed } from "../lib/reauth";
import { useAction } from "../lib/useAction";
import { deviceLabel, registerPasskey } from "../lib/webauthn";
import { shellLabel, useShell } from "../lib/shell";
import { meQuery, personMeQuery } from "../queries";

export default function Continue() {
  const qc = useQueryClient();
  const me = useQuery(meQuery);
  const signIn = useQuery(personMeQuery);
  const apps = useShell();
  const params = new URLSearchParams(window.location.search);
  const app = params.get("app") ?? "";
  const next = params.get("next") ?? "";
  const { run, busy, error } = useAction();
  const [made, setMade] = useState(false);

  const entry = apps.find((a) => a.app === app);
  const label = entry ? shellLabel(entry) : app ? app.charAt(0).toUpperCase() + app.slice(1) : "This app";
  const held = (() => {
    try {
      const u = new URL(next, window.location.origin);
      return u.pathname === "/oauth2/authorize" ? { clientId: u.searchParams.get("client_id") ?? "", requestUri: u.searchParams.get("request_uri") ?? "" } : null;
    } catch {
      return null;
    }
  })();

  function proceed() {
    if (!held) return;
    run(async () => {
      await post("/api/signin/continue", held);
      followNext();
    }, "Couldn't continue", { holdOnSuccess: true });
  }

  function addPasskey() {
    run(async () => {
      try {
        await registerPasskey(deviceLabel());
      } catch (e) {
        if (confirmFirst(e, "Your passkey", { act: "passkey" })) return;
        throw passkeyTrouble(e);
      }
      setMade(true);
      await qc.invalidateQueries({ queryKey: personMeQuery.queryKey });
    }, "Couldn't make the passkey");
  }

  // Back from confirming: carry on with the passkey, and if this browser
  // makes one only on a press, the link is still there for it.
  useEffect(() => {
    if (resumed("passkey")) addPasskey();
    // Once, on arriving.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  function switchAccount() {
    run(async () => {
      await post("/api/auth/logout");
      // Back to the one sign-in page, carrying the request along.
      window.location.assign(`/login?${new URLSearchParams({ next, app })}`);
    }, "Couldn't sign out", { holdOnSuccess: true });
  }

  const name = me.data ? me.data.displayName || me.data.handle : "";
  const first = name.split(/\s+/)[0] || name;
  return (
    <div className="flex min-h-screen items-center justify-center px-4">
      <div className="w-full max-w-sm space-y-5 rounded-xl border border-veil-edge bg-veil p-6">
        <div className="space-y-1 text-center">
          <h1 className="flex items-center justify-center gap-2 text-xl font-semibold text-ink">
            <Logo className="h-7" />
            Sign in to {label}
          </h1>
          <p className="text-sm text-ink-muted">with your fog account</p>
        </div>

        {me.data && (
          <div className="flex items-center gap-3 rounded-lg border border-veil-edge bg-fog-950/40 px-4 py-3">
            <PersonAvatar name={name} avatar={me.data.avatar} className="size-12" text="text-base" />
            <div className="min-w-0">
              <p className="truncate text-sm font-medium text-ink">{name}</p>
              <p className="truncate font-mono text-xs text-ink-muted">@{me.data.handle}</p>
            </div>
          </div>
        )}

        {held ? (
          <button type="button" onClick={proceed} disabled={busy || !me.data} autoFocus
            className="w-full rounded-md bg-accent py-2 text-sm font-semibold text-accent-on hover:bg-accent-hover disabled:opacity-50">
            Continue as {first}
          </button>
        ) : (
          <p className="text-sm text-warn">This sign-in link isn't valid. Go back to the app and sign in again.</p>
        )}
        {held && couldAddPasskey(signIn.data) && (
          <p className="text-center text-sm text-ink-muted">
            <button type="button" onClick={addPasskey} disabled={busy} className="text-ink underline decoration-edge-strong underline-offset-[3px] hover:decoration-current disabled:opacity-50">
              Create a passkey
            </button>{" "}
            to skip your password next time
          </p>
        )}
        {made && <p className="text-center text-sm text-ink-muted">Passkey created. It signs you in from now on.</p>}
        <div className="space-y-1.5">
          <button type="button" onClick={switchAccount} disabled={busy}
            className="w-full rounded-md border border-edge py-2 text-sm text-ink hover:bg-hover disabled:opacity-50">
            Use a different account
          </button>
          <p className="text-center text-hint text-ink-muted">That signs this browser out of fog and the apps it signed in to.</p>
        </div>
        {error && <p className="text-sm text-warn">{error}</p>}
      </div>
    </div>
  );
}
