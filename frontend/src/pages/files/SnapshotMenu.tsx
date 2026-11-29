// The clock menu: every night fog has a copy of, newest first, and the
// way to look at one. Choosing a snapshot re-opens the current folder as
// it was then; the page goes read-only and grows a Restore. Also the
// "Snapshot now" for the impatient, and a pointer at the policy when
// backups are off.

import { useState } from "react";
import { Link } from "react-router-dom";
import { useMutation, useQuery } from "@tanstack/react-query";
import { get, post, type FileSnapshot, type OffsiteFilesResponse, type OffsiteFilesSnapshot } from "../../api";
import { Spinner } from "../../components/Async";
import { useConfirm } from "../../components/ConfirmDialog";
import { formatBytes, timeAgo } from "../../lib/format";
import { paths } from "../../lib/paths";
import { useSnapshots } from "../../lib/useFiles";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/fog-ui/ui/dropdown-menu";

export default function SnapshotMenu({
  at,
  onPick,
  onSnapshotNow,
  className,
}: {
  at?: number;
  onPick: (s: FileSnapshot | null) => void;
  onSnapshotNow: () => void;
  className: string;
}) {
  const [open, setOpen] = useState(false);
  const [ask, dialog] = useConfirm();
  const q = useSnapshots(open || at !== undefined);
  const list = q.data?.snapshots ?? [];
  const st = q.data?.status;
  const current = list.find((s) => s.id === at);
  // Snapshots that exist only in an offsite locker: this box never made
  // them, or pruned its copy. They restore whole, into Files, as a job.
  const offsite = useQuery({
    queryKey: ["offsite-files"],
    queryFn: () => get<OffsiteFilesResponse>("/api/offsite/files"),
    enabled: open,
    staleTime: 60_000,
  });
  const cloudOnly = (offsite.data?.snapshots ?? []).filter((s) => !s.local);
  const [cloudNote, setCloudNote] = useState("");
  const restoreCloud = useMutation({
    mutationFn: (s: OffsiteFilesSnapshot) => post("/api/offsite/files/restore", { target: s.target, stamp: s.stamp }),
    onSuccess: () => { setCloudNote("Restore started — watch the jobs tray."); },
    onError: (e) => setCloudNote(e instanceof Error ? e.message : "Restore failed to start"),
  });

  // The small bordered buttons that sit at the end of a row.
  const IN_ROW = "shrink-0 rounded border border-edge px-2 py-0.5 text-xs font-medium text-ink";

  return (
    <>
      {/* Outside the menu, so answering it (which closes the menu) doesn't unmount it. */}
      {dialog}
      <DropdownMenu open={open} onOpenChange={setOpen}>
        <DropdownMenuTrigger className={`${className} ${at ? "border-warn/30 text-warn" : ""}`} title="Browse a snapshot">
          ⏱ {current ? new Date(current.createdAt).toLocaleDateString(undefined, { month: "short", day: "numeric" }) : "Today"} ▾
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start" className="w-80 text-xs">
          <DropdownMenuItem onSelect={() => onPick(null)} className={`text-xs ${at ? "" : "font-semibold"}`}>
            Today (live)
          </DropdownMenuItem>
          <DropdownMenuSeparator />
          {q.isPending ? (
            <p className="flex items-center gap-2 px-2 py-1.5 text-ink-muted"><Spinner /> Reading snapshots…</p>
          ) : q.isError ? (
            <p className="px-2 py-1.5 text-warn">Could not read the snapshots.</p>
          ) : list.length === 0 ? (
            <p className="px-2 py-1.5 text-ink-muted">
              {st?.enabled === false ? (
                <>Drive backups are off. <Link to={paths.settings("storage/backups", "policy")} className="underline">Policy</Link></>
              ) : st?.hourUTC === null ? (
                <>No snapshots yet — set a backup hour in <Link to={paths.settings("storage/backups", "policy")} className="underline">Policy</Link>, or take one now.</>
              ) : (
                "No snapshots yet."
              )}
            </p>
          ) : (
            <DropdownMenuGroup className="max-h-72 overflow-y-auto">
              {list.map((s) => (
                <DropdownMenuItem
                  key={s.id}
                  onSelect={() => onPick(s)}
                  className={`justify-between gap-3 text-xs ${s.id === at ? "font-semibold" : ""}`}
                >
                  <span>
                    {new Date(s.createdAt).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}
                    <span className="text-ink-muted"> · {timeAgo(s.createdAt)}</span>
                  </span>
                  <span className="shrink-0 text-ink-muted">
                    {s.files.toLocaleString()} files · {formatBytes(s.bytes)}
                    {s.mode === "mirror" ? " · mirror" : ""}
                    {s.warnings > 0 ? ` · ${s.warnings} torn` : ""}
                    {s.offsite === "stored" || s.offsite === "verified" ? <span title={s.offsite === "verified" ? "verified offsite" : "copied offsite"}> · ☁</span> : ""}
                  </span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
          )}
          {cloudOnly.length > 0 && (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuLabel className="group-label">In the locker only</DropdownMenuLabel>
              <DropdownMenuGroup className="max-h-40 overflow-y-auto">
                {cloudOnly.map((s) => (
                  <div key={s.target + s.stamp} className="flex items-center justify-between gap-3 px-2 py-1.5 text-ink-muted">
                    <span>
                      ☁ {new Date(s.createdAt).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" })}
                      <span className="text-ink-muted"> · {s.files.toLocaleString()} files · {formatBytes(s.bytes)} · {s.target}</span>
                    </span>
                    <DropdownMenuItem
                      disabled={restoreCloud.isPending}
                      onSelect={async (e) => {
                        e.preventDefault();
                        const ok = await ask({
                          title: `Restore everything from ${s.stamp}?`,
                          body: `Every file in the ${s.target} copy comes back into Drive. Files that differ are overwritten; nothing is deleted.`,
                          action: "Restore all",
                          danger: true,
                        });
                        if (ok) restoreCloud.mutate(s);
                      }}
                      className={IN_ROW}
                    >
                      Restore all
                    </DropdownMenuItem>
                  </div>
                ))}
              </DropdownMenuGroup>
              {cloudNote && <p className="px-2 py-1 text-ink-muted">{cloudNote}</p>}
            </>
          )}
          <DropdownMenuSeparator />
          <div className="flex items-center justify-between px-2 py-1.5">
            <DropdownMenuItem onSelect={onSnapshotNow} disabled={!!st?.running || st?.enabled === false} className={IN_ROW}>
              {st?.running ? "Snapshot running…" : "Snapshot now"}
            </DropdownMenuItem>
            <DropdownMenuItem asChild className="px-1 py-0.5 text-xs text-ink-muted focus:text-ink">
              <Link to={paths.settings("storage/backups")}>Backups ›</Link>
            </DropdownMenuItem>
          </div>
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  );
}
