// How fog reaches you: Web Push for this browser, your own ntfy topic, and
// quiet hours. These are yours, not any one feature's — fog's notices about
// your sign-in and every app that notifies you go where these say.
// They live on the server because they steer what it does (whether it wakes
// a phone).

import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { get, put, type NotifyPrefs } from "../api";
import { ErrorLine, errorText } from "./Async";
import { control } from "./Field";
import { confirmFirst } from "../lib/reauth";
import { disablePush, enablePush, pushState, type PushState } from "../lib/push";
import { useErrorLine } from "../lib/useErrorLine";

const PATH = "/api/people/me/notifications";
const prefsKey = ["notify-prefs"] as const;

function withZone(p: NotifyPrefs): NotifyPrefs {
  return {
    ...p,
    dnd: {
      enabled: p.dnd.enabled,
      start: p.dnd.start || "22:00",
      end: p.dnd.end || "07:00",
      tz: p.dnd.tz || Intl.DateTimeFormat().resolvedOptions().timeZone || "UTC",
    },
  };
}

export default function NotificationSettings() {
  const qc = useQueryClient();
  const q = useQuery({ queryKey: prefsKey, queryFn: async () => withZone(await get<NotifyPrefs>(PATH)) });
  const prefs = q.data;
  // Only the edits are local; until something is typed, and again after
  // each save, the form reads the stored preferences straight through.
  const [edits, setEdits] = useState<NotifyPrefs | null>(null);
  const draft = edits ?? prefs;
  const err = useErrorLine();
  const [busy, setBusy] = useState("");
  const [saved, setSaved] = useState(false);
  // Push is a fact about this browser, read from it, not from the prefs.
  const [push, setPush] = useState<PushState>("checking");

  useEffect(() => {
    pushState().then(setPush);
  }, []);

  const dirty = !!prefs && !!edits && JSON.stringify(prefs) !== JSON.stringify(edits);

  async function store(next: NotifyPrefs) {
    qc.setQueryData(prefsKey, withZone(await put<NotifyPrefs>(PATH, next)));
    setEdits(null);
  }

  async function save() {
    if (!draft) return;
    setBusy("save");
    err.clear();
    setSaved(false);
    try {
      await store(draft);
      setSaved(true);
    } catch (e) {
      if (!confirmFirst(e, "Your notifications")) err.set(errorText(e, "Couldn't save"));
    } finally {
      setBusy("");
    }
  }

  async function togglePush() {
    if (!draft) return;
    setBusy("push");
    err.clear();
    try {
      if (push === "on") {
        setPush(await disablePush());
        await store({ ...draft, pushEnabled: false });
      } else {
        const state = await enablePush();
        setPush(state);
        if (state === "denied") err.set("Notifications are blocked for this site in the browser.");
        if (state === "on") await store({ ...draft, pushEnabled: true });
      }
    } catch (e) {
      if (!confirmFirst(e, "Your notifications")) err.set(errorText(e, push === "on" ? "Couldn't turn off push" : "Couldn't turn on push"));
    } finally {
      setBusy("");
    }
  }

  if (!draft) {
    const failed = q.isError ? errorText(q.error, "Couldn't load your notification settings") : "";
    return <p className={`text-hint ${failed ? "text-warn" : "text-ink-muted"}`}>{failed || "Loading…"}</p>;
  }
  const dnd = draft.dnd;
  const setDnd = (patch: Partial<NotifyPrefs["dnd"]>) => setEdits({ ...draft, dnd: { ...dnd, ...patch } });

  return (
    <div className="space-y-6">
      <section className="space-y-2">
        <h3 className="subhead">Push to this browser</h3>
        {push === "unsupported" && <p className="text-hint text-ink-muted">This browser can't receive Web Push. On iOS, add fog to the Home Screen first.</p>}
        {push === "denied" && <p className="text-hint text-warn">Notifications are blocked for this site. Allow them in the browser's site settings, then come back.</p>}
        {push === "checking" && <p className="text-hint text-ink-muted">Checking…</p>}
        {(push === "off" || push === "on") && (
          <div className="flex items-center gap-3">
            <button
              onClick={togglePush}
              disabled={busy === "push"}
              className={`rounded-md border px-3 py-1.5 text-sm disabled:opacity-50 ${push === "on" ? "border-edge text-ink hover:bg-hover" : "border-accent/40 text-accent hover:bg-accent/10"}`}>
              {busy === "push" ? "Working…" : push === "on" ? "Turn off push here" : "Turn on push here"}
            </button>
            <span className="text-hint text-ink-muted">{push === "on" ? "This browser is subscribed." : "Not subscribed on this browser."}</span>
          </div>
        )}
        <p className="text-hint text-ink-muted">A push says what happened and where, never more than you'd want on a lock screen. Signing this browser out stops its pushes.</p>
      </section>

      <section className="space-y-2">
        <h3 className="subhead">ntfy</h3>
        <input
          value={draft.ntfyTopic}
          onChange={(e) => setEdits({ ...draft, ntfyTopic: e.target.value })}
          maxLength={64}
          placeholder="topic (optional)"
          aria-label="ntfy topic"
          className={`${control} w-full`}
        />
        <p className="text-hint text-ink-muted">A topic on this fog's ntfy server that only you subscribe to.</p>
      </section>

      <section className="space-y-2">
        <h3 className="subhead">Quiet hours</h3>
        <label className="flex items-center gap-2 text-cell text-ink">
          <input type="checkbox" checked={dnd.enabled} onChange={(e) => setDnd({ enabled: e.target.checked })} />
          Hold notifications overnight
        </label>
        <div className={`flex flex-wrap items-center gap-2 text-cell text-ink-muted ${dnd.enabled ? "" : "opacity-50"}`}>
          <span>from</span>
          <input type="time" value={dnd.start} disabled={!dnd.enabled} onChange={(e) => setDnd({ start: e.target.value })} className={control} aria-label="Quiet hours start" />
          <span>to</span>
          <input type="time" value={dnd.end} disabled={!dnd.enabled} onChange={(e) => setDnd({ end: e.target.value })} className={control} aria-label="Quiet hours end" />
          <input
            value={dnd.tz}
            disabled={!dnd.enabled}
            onChange={(e) => setDnd({ tz: e.target.value })}
            className={`${control} w-44`}
            aria-label="Time zone"
            placeholder="Europe/London"
            list="fog-tz"
          />
          <datalist id="fog-tz">
            {tzOptions().map((z) => (
              <option key={z} value={z} />
            ))}
          </datalist>
        </div>
        <p className="text-hint text-ink-muted">Pushes and ntfy stay quiet in the window, except what names you or is about your sign-in.</p>
      </section>

      <div className="flex items-center gap-3">
        <button
          onClick={save}
          disabled={!dirty || busy === "save"}
          className="rounded-md bg-accent px-3 py-1.5 text-sm font-semibold text-accent-on hover:bg-accent-hover disabled:opacity-40">
          {busy === "save" ? "Saving…" : "Save"}
        </button>
        {saved && !dirty && <span className="text-hint text-ink-muted">Saved.</span>}
      </div>

      <ErrorLine error={err.error} className="text-hint text-warn" />
    </div>
  );
}

function tzOptions(): string[] {
  try {
    const anyIntl = Intl as unknown as { supportedValuesOf?: (k: string) => string[] };
    return anyIntl.supportedValuesOf ? anyIntl.supportedValuesOf("timeZone") : [];
  } catch {
    return [];
  }
}
