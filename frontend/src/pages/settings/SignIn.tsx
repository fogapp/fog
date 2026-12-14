// Settings › People & access › Your sign-in: your own passkeys and
// password, and the one place to add a passkey — the only other place that
// offers one is accepting an invite, which the operator who set the box up
// never did, so without it they could not use an app that asks for one.
// Below them, what recently happened to your sign-in: fog also tells you of
// each change through your notifications (push, ntfy), set just below.

import { useEffect, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { del, type AccountEvent, type PersonCredential } from "../../api";
import { passkeyTrouble } from "../../lib/passkeyOffer";
import { confirmFirst, resumed } from "../../lib/reauth";
import { ErrorLine, LoadError, Loading, errorText, phaseOf } from "../../components/Async";
import Button from "../../components/Button";
import { useConfirm } from "../../components/ConfirmDialog";
import Field from "../../components/Field";
import { StatusLine } from "../../components/Section";
import SettingsLink from "../../components/SettingsLink";
import NotificationSettings from "../../components/NotificationSettings";
import { deviceLabel, passkeysSupported, registerPasskey } from "../../lib/webauthn";
import { useErrorLine } from "../../lib/useErrorLine";
import { formatDate, formatDateTime } from "../../lib/format";
import { SettingsPage } from "./Frame";
import { personMeQuery } from "../../queries";

export default function SignIn() {
  const [ask, dialog] = useConfirm();
  const qc = useQueryClient();
  const me = useQuery(personMeQuery);
  const [label, setLabel] = useState("");
  const [adding, setAdding] = useState(false);
  const err = useErrorLine();
  const add = useMutation({
    mutationFn: (name: string) => registerPasskey(name.trim() || deviceLabel()),
    onMutate: err.clear,
    onSuccess: () => { setAdding(false); setLabel(""); return qc.invalidateQueries({ queryKey: personMeQuery.queryKey }); },
    onError: (e, name) => { if (!confirmFirst(e, "Your sign-in", { act: "passkey", data: name })) err.set(errorText(passkeyTrouble(e), "The passkey wasn't added")); },
  });
  // Back from confirming: carry on with the passkey they were adding. Some
  // browsers make one only on a press, so the form is open too, saying so.
  const { mutate: addNamed } = add;
  useEffect(() => {
    const was = resumed("passkey");
    if (!was) return;
    setLabel(was.data ?? "");
    setAdding(true);
    addNamed(was.data ?? "", {
      onError: (e) => { if (e instanceof DOMException && e.name === "NotAllowedError") err.set("That's confirmed. Press Add passkey to finish."); },
    });
  }, [addNamed, err]);
  const remove = useMutation({
    mutationFn: (id: number) => del(`/api/people/me/credentials/${id}`),
    onMutate: err.clear,
    onSuccess: () => qc.invalidateQueries({ queryKey: personMeQuery.queryKey }),
    onError: (e) => { if (!confirmFirst(e, "Your sign-in")) err.set(errorText(e, "Could not remove it")); },
  });

  const creds: PersonCredential[] = me.data?.credentials ?? [];
  const canAdd = !!me.data?.passkeysAvailable && passkeysSupported();
  const phase = phaseOf(me, creds.length);

  return (
    <SettingsPage
      description={<>How you, <span className="font-mono">{me.data?.person.handle ?? "…"}</span>, sign in to fog — and to the apps that sign you in with fog. An app that asks for a passkey takes your password until you add one, and only a passkey after.</>}
      actions={
        !adding && canAdd && (
          <Button onClick={() => { setAdding(true); setLabel(deviceLabel()); err.clear(); }}>Add passkey</Button>
        )
      }
    >
      {phase === "loading" && <Loading label="Reading your sign-in…" />}
      {phase === "error" && <LoadError label="Couldn't read your sign-in." error={me.error} onRetry={() => me.refetch()} />}
      {me.data && !canAdd && (
        <StatusLine tone="idle">
          {me.data.passkeysAvailable
            ? "This browser can't make passkeys."
            : <>Passkeys need fog at its domain over https. Set one up under <SettingsLink to="network/domain" />, then open fog there to add a passkey.</>}
        </StatusLine>
      )}

      {creds.length > 0 && (
        <ul className="divide-y divide-divider/60 rounded-lg border border-veil-edge bg-veil">
          {creds.map((c) => (
            <li key={c.id} className="flex items-center gap-3 px-4 py-3">
              <div className="min-w-0 flex-1">
                <p className="text-sm font-medium text-ink">{c.kind === "passkey" ? `Passkey · ${c.label || "unnamed"}` : "Password"}</p>
                <p className="text-xs text-ink-muted">
                  Added {formatDate(c.createdAt)}
                  {c.lastUsedAt && <> · last used {formatDate(c.lastUsedAt)}</>}
                </p>
              </div>
              {creds.length > 1 && (
                <Button
                  size="sm"
                  variant="danger"
                  onClick={async () => {
                    const what = c.kind === "passkey" ? `the passkey "${c.label || "unnamed"}"` : "your password";
                    if (await ask({ title: `Remove ${what}?`, body: "You won't be able to sign in with it any more.", action: "Remove", danger: true })) remove.mutate(c.id);
                  }}
                  disabled={remove.isPending}
                >
                  {remove.isPending && remove.variables === c.id ? "Removing…" : "Remove"}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}

      {adding && (
        <form
          className="space-y-4 rounded-lg border border-veil-edge bg-veil p-4"
          onSubmit={(e) => {
            e.preventDefault();
            add.mutate(label);
          }}
        >
          <div className="max-w-sm">
            <Field label="Name" autoFocus value={label} onChange={(e) => setLabel(e.target.value)} placeholder="the device it lives on"
              hint="Your browser or password manager asks where to keep it." />
          </div>
          <div className="flex items-center gap-3">
            <Button type="submit" variant="primary" disabled={add.isPending}>
              {add.isPending ? "Waiting for the passkey…" : "Add passkey"}
            </Button>
            <Button type="button" onClick={() => { setAdding(false); setLabel(""); err.clear(); }}>Cancel</Button>
          </div>
        </form>
      )}

      <ErrorLine error={err.error} />

      {(me.data?.activity?.length ?? 0) > 0 && (
        <section className="space-y-2">
          <h2 className="text-sm font-semibold text-ink">Recent changes</h2>
          <p className="text-xs text-ink-muted">
            If you don't recognise one, change your password and sign out the sessions you don't know. fog also tells you of each through your notifications, when you have them on.
          </p>
          <ul className="divide-y divide-divider/60 rounded-lg border border-veil-edge bg-veil">
            {me.data!.activity.map((e: AccountEvent, i: number) => (
              <li key={`${e.at}-${i}`} className="flex items-center gap-3 px-4 py-2">
                <p className="min-w-0 flex-1 text-sm text-ink">{e.summary}</p>
                <p className="shrink-0 text-xs text-ink-muted">{formatDateTime(e.at)}</p>
              </li>
            ))}
          </ul>
        </section>
      )}
      <section className="space-y-3">
        <h2 className="text-sm font-semibold text-ink">How fog reaches you</h2>
        <NotificationSettings />
      </section>
      {dialog}
    </SettingsPage>
  );
}
