// What the machine has and is carrying, in one line beside the Add app
// tabs: a small memory bar with the installed apps on it, then the memory
// in use, the cores, the free disk. The number a person needs while
// browsing is "how much room is left", and it is here rather than on every
// card; the fuller account is on an app's own listing.

import { approx, useCapacity } from "../../lib/useCapacity";

export default function MachineSummary() {
  const cap = useCapacity().data;
  if (!cap) return null;
  const { host, apps } = cap;
  const appsMem = apps.reduce((n, a) => n + a.memUsage, 0);
  const other = Math.max(0, host.memUsed - appsMem);
  const running = apps.filter((a) => a.running).length;
  const facts = [
    host.memTotal > 0 ? `${approx(host.memUsed)} of ${approx(host.memTotal)} memory` : "memory not measured yet",
    host.cores > 0 ? `${host.cores} ${host.cores === 1 ? "core" : "cores"}` : "",
    host.diskTotal > 0 ? `${approx(host.diskFree)} disk free` : "",
  ].filter(Boolean);
  const detail = [
    apps.length === 0 ? "Nothing installed yet" : `${running} of ${apps.length} ${apps.length === 1 ? "app" : "apps"} running`,
    host.memTotal > 0 ? `apps ${approx(appsMem)}, system ${approx(other)}, free ${approx(Math.max(0, host.memTotal - host.memUsed))} of ${approx(host.memTotal)} memory` : "",
    host.diskTotal > 0 ? `${approx(host.diskFree)} free of ${approx(host.diskTotal)} on the data disk` : "",
  ].filter(Boolean).join(" · ");
  const pct = (bytes: number) => `${Math.min(100, (bytes / host.memTotal) * 100)}%`;
  return (
    <p className="flex min-w-0 flex-wrap items-center justify-end gap-x-2.5 gap-y-1 pb-2.5 text-hint text-ink-muted" title={detail}>
      <span className="font-medium text-ink">This machine</span>
      {host.memTotal > 0 && (
        <span className="flex h-1.5 w-20 shrink-0 overflow-hidden rounded-full bg-fog-800" role="img" aria-label={detail}>
          <span className="h-full shrink-0 bg-fog-400" style={{ width: pct(appsMem) }} />
          <span className="h-full shrink-0 bg-fog-600" style={{ width: pct(other) }} />
        </span>
      )}
      <span className="tabular-nums">{facts.join(" · ")}</span>
    </p>
  );
}
