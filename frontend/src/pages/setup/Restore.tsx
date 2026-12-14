// Bringing an old server back instead of setting up a new one: from a
// recovery kit in hand, or from the offsite locker that holds one.

import { useRef, useState } from "react";
import { post, postForm, type LockerPreview } from "../../api";
import { ErrorLine } from "../../components/Async";
import Field from "../../components/Field";
import { formatDate, formatDateTime } from "../../lib/format";
import { useAction } from "../../lib/useAction";
import { usePollUntilRestart } from "../../lib/usePollUntilRestart";
import { Choice, Head } from "./parts";

export default function Restore() {
  const [from, setFrom] = useState<"kit" | "cloud">("kit");
  const { run, busy, error, setError } = useAction();

  // Full-server DR door: restore an encrypted recovery kit instead of
  // starting fresh. fogd restores its state and restarts; the page reloads
  // into the recovered server's login.
  const [kitPassphrase, setKitPassphrase] = useState("");
  const kitRef = useRef<HTMLInputElement>(null);
  // The other DR door: the kit is in an offsite locker. Credentials and
  // the passphrase are enough; fog looks first, then restores the newest
  // kit exactly as an uploaded one.
  const [cloud, setCloud] = useState({ endpoint: "", region: "", bucket: "", prefix: "", keyId: "", secret: "", passphrase: "", lockerId: "" });
  const [preview, setPreview] = useState<LockerPreview | null>(null);
  // A legacy kit cannot prove its date; restoring one needs an explicit
  // go-ahead from the operator, who has read the warning.
  const [acceptLegacyKit, setAcceptLegacyKit] = useState(false);
  const setCloudField = (k: keyof typeof cloud) => (e: React.ChangeEvent<HTMLInputElement>) => setCloud({ ...cloud, [k]: e.target.value });
  // Consent names the exact kit the preview showed (name and digest): a kit
  // swapped in afterwards does not inherit it.
  const cloudBody = (dryRun: boolean) => ({
    ...cloud, name: "offsite", pathStyle: true, dryRun,
    acceptLegacyKit: acceptLegacyKit && preview?.newestKit ? { name: preview.newestKit.name, sha256: preview.newestKit.sha256 ?? "" } : null,
    // The restore opens exactly the kit the preview showed, or nothing.
    kit: !dryRun && preview?.newestKit && !preview.newestKit.error ? { name: preview.newestKit.name, sha256: preview.newestKit.sha256 ?? "" } : null,
  });

  async function lookInLocker() {
    setPreview(null);
    setAcceptLegacyKit(false);
    const found = await run(() => post<LockerPreview>("/api/setup/restore-offsite", cloudBody(true)), "Couldn't open the locker");
    if (found) setPreview(found);
  }

  async function restoreFromLocker() {
    await run(
      async () => {
        await post("/api/setup/restore-offsite", cloudBody(false));
        restart.begin({ intervalMs: 3000, deadlineMs: 3 * 60_000 });
      },
      "Restore failed",
      { holdOnSuccess: true },
    );
  }
  // Down-then-up: a poll landing before fogd actually restarts must not
  // reload into the OLD process while the screen claims "Restoring…".
  const restart = usePollUntilRestart();

  async function restoreKit() {
    const file = kitRef.current?.files?.[0];
    if (!file) {
      setError("Choose a recovery kit (.enc) first");
      return;
    }
    await run(
      async () => {
        const form = new FormData();
        form.append("kit", file);
        form.append("passphrase", kitPassphrase);
        await postForm("/api/setup/restore-kit", form);
        restart.begin({ intervalMs: 3000, deadlineMs: 3 * 60_000 });
      },
      "Restore failed",
      { holdOnSuccess: true },
    );
  }

  if (restart.state !== "idle") {
    return (
      <div className="space-y-2 py-6 text-center">
        <p className="text-sm font-semibold text-ink">Restoring…</p>
        {restart.timedOut ? (
          <p className="text-sm text-warn">
            fog hasn&apos;t come back yet. The restore may still be running — reload this page
            manually in a minute and sign in with the recovered admin account.
          </p>
        ) : (
          <p className="text-sm text-ink-muted">
            fog is restarting with the recovered state. This page reloads when
            it&apos;s back — sign in with the recovered admin account.
          </p>
        )}
      </div>
    );
  }

  return (
    <>
      <Head title="Restore a server">Its apps, settings and secrets come back as they were.</Head>
      <Choice label="Where the backup is" value={from} onChange={(v) => { setFrom(v); setError(""); }}
        options={[{ id: "kit", label: "Recovery kit" }, { id: "cloud", label: "Offsite backup" }]} />
      <div className="-mx-2 min-h-0 flex-1 space-y-3 overflow-y-auto px-2 pb-4 [scrollbar-width:thin]">
        {from === "kit" ? (
          <>
            <p className="text-xs text-ink-muted">
              The encrypted kit fog wrote beside your backups (fog-recovery-kit-*.enc)
              restores the vault master key, apps, and settings of the old server.
            </p>
            <input ref={kitRef} type="file" accept=".enc"
              className="block w-full text-xs text-ink-muted file:mr-3 file:rounded file:border file:border-edge file:bg-fog-800 file:px-3 file:py-1.5 file:text-xs file:text-ink" />
            <Field label="Kit passphrase" type="password" value={kitPassphrase}
              onChange={(e) => setKitPassphrase(e.target.value)} />
            <button type="button" onClick={restoreKit} disabled={busy}
              className="w-full rounded-md border border-edge py-2 text-sm font-semibold text-ink hover:bg-fog-800 disabled:opacity-50">
              {busy ? "Restoring…" : "Restore recovery kit"}
            </button>
          </>
        ) : (
          <>
            <p className="text-xs text-ink-muted">
              The bucket fog backed up to, its key, and the kit passphrase. Fog opens the locker, shows what is in it,
              and restores the newest kit; afterwards, Backups → Offsite → Recover everything brings the apps and Drive back.
            </p>
            <div className="grid grid-cols-2 gap-3">
              <Field label="Endpoint" value={cloud.endpoint} onChange={setCloudField("endpoint")} placeholder="https://s3.us-west-004.backblazeb2.com" />
              <Field label="Region" value={cloud.region} onChange={setCloudField("region")} placeholder="us-west-004" />
              <Field label="Bucket" value={cloud.bucket} onChange={setCloudField("bucket")} />
              <Field label="Prefix" value={cloud.prefix} onChange={setCloudField("prefix")} placeholder="optional" />
              <Field label="Key id" value={cloud.keyId} onChange={setCloudField("keyId")} autoComplete="off" />
              <Field label="Secret" type="password" value={cloud.secret} onChange={setCloudField("secret")} autoComplete="new-password" />
            </div>
            <Field label="Kit passphrase" type="password" value={cloud.passphrase} onChange={setCloudField("passphrase")} />
            <Field label="Locker id (only if the prefix holds several)" value={cloud.lockerId} onChange={setCloudField("lockerId")} />
            {preview && (
              <div className="rounded-md border border-hair bg-fog-950/40 p-3 text-xs text-ink-muted">
                <p className="font-medium text-ink">Locker “{preview.name}” · created {formatDate(preview.createdAt)}</p>
                <p>{preview.kits.length} recovery kit{preview.kits.length === 1 ? "" : "s"}{preview.kits[0] ? ` · newest ${preview.kits[0].stamp}` : ""}</p>
                <p>{preview.apps.length > 0 ? `Apps: ${preview.apps.join(", ")}` : "No app snapshots yet"}</p>
                <p>{preview.files.length > 0 ? `Drive snapshots: ${preview.files.length}` : "No Drive snapshots"}</p>
                {preview.index?.fellBack && (
                  <div className="mt-2 rounded border border-warn/30 bg-warn/10 p-2 text-ink">
                    <p className="font-medium">The newest index in this locker could not be read</p>
                    <p>The apps and Drive snapshots above come from an older one, so newer backups may be missing from this list. Someone with access to the bucket may have tampered with it.</p>
                  </div>
                )}
                {preview.newestKit?.fellBack && !preview.newestKit.error && (
                  <div className="mt-2 rounded border border-warn/30 bg-warn/10 p-2 text-ink">
                    <p className="font-medium">This is not the newest recovery kit</p>
                    <p>
                      {preview.newestKit.latest && preview.newestKit.latest !== preview.newestKit.name
                        ? `fog's newest kit, ${preview.newestKit.latest}, could not be used`
                        : "A newer kit in the bucket could not be used"}
                      {`; restoring ${preview.newestKit.name} brings this machine back as it was then — secrets and settings changed since are lost.`}
                    </p>
                  </div>
                )}
                {(preview.newestKit?.skipped ?? []).map((sk) => (
                  <p key={sk.name} className="mt-1 text-warn">Skipped {sk.name}: {sk.reason}</p>
                ))}
                {preview.newestKit?.error && (
                  <p className="mt-2 text-warn">The newest kit can't be used: {preview.newestKit.error}</p>
                )}
                {preview.newestKit && !preview.newestKit.error && !preview.newestKit.legacy && preview.newestKit.date && (
                  <p>Kit sealed {formatDateTime(preview.newestKit.date)}</p>
                )}
                {preview.newestKit?.legacy && (
                  <div className="mt-2 rounded border border-warn/30 bg-warn/10 p-2 text-ink">
                    <p className="font-medium">Legacy kit — its date can't be verified</p>
                    <p>
                      Written by an older fog{preview.newestKit.date ? `, dated ${formatDateTime(preview.newestKit.date)} inside` : ""}: {preview.newestKit.warning}
                    </p>
                    <label className="mt-1 flex items-center gap-2">
                      <input type="checkbox" checked={acceptLegacyKit} onChange={(e) => setAcceptLegacyKit(e.target.checked)} />
                      I've checked that date; restore this kit anyway
                    </label>
                  </div>
                )}
              </div>
            )}
            <div className="flex gap-2">
              <button type="button" onClick={lookInLocker} disabled={busy || !cloud.endpoint || !cloud.bucket || !cloud.keyId || !cloud.secret || !cloud.passphrase}
                className="flex-1 rounded-md border border-edge py-2 text-sm font-semibold text-ink hover:bg-fog-800 disabled:opacity-50">
                {busy && !preview ? "Opening the locker…" : "Look in the locker"}
              </button>
              <button type="button" onClick={restoreFromLocker} disabled={busy || !preview || preview.kits.length === 0 || !!preview.newestKit?.error || (!!preview.newestKit?.legacy && !acceptLegacyKit)}
                className="flex-1 rounded-md bg-accent py-2 text-sm font-semibold text-accent-on hover:bg-accent-hover disabled:opacity-50">
                {busy && preview ? "Restoring…" : "Restore from this locker"}
              </button>
            </div>
          </>
        )}
        <ErrorLine error={error} />
      </div>
    </>
  );
}
