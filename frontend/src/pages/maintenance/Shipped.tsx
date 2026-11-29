// Shipped: the moment a case's change goes live. Once the plan has
// deployed, the case says so plainly — the mod or patch is running — and
// offers the app itself, in a new tab, to go and see it. It stays after
// the case closes (the proposal and its workspace don't), so the case
// ends on what it achieved.

import { ExternalLink, PartyPopper } from "lucide-react";
import type { CaseDetail } from "../../api";
import { buttonClass } from "../../components/Button";
import { useApps } from "../../lib/useApps";

export default function Shipped({ detail }: { detail: CaseDetail }) {
  const c = detail.case;
  const plan = detail.plan;
  const apps = useApps();
  const live = !!c.appliedCommit && !!plan && (c.status === "watching" || c.status === "closed");
  if (!live) return null;
  const a = apps.data?.find((x) => x.name === c.app);
  const host = a?.hosts?.[0];
  const openURL =
    c.app === "fog"
      ? window.location.origin
      : host
        ? `https://${host}`
        : a && a.hostPort > 0
          ? `http://${window.location.hostname}:${a.hostPort}`
          : null;
  const what = plan.mod ? <>The mod <span className="font-mono">{plan.mod}</span> is</> : "The patch is";
  const until = c.watchUntil ? new Date(c.watchUntil).toLocaleTimeString([], { hour: "numeric", minute: "2-digit" }) : "";
  return (
    <div className="flex flex-wrap items-center gap-4 rounded-lg border border-accent/40 bg-accent/10 p-4">
      <PartyPopper className="size-8 shrink-0 text-accent" aria-hidden />
      <div className="min-w-0 flex-1">
        <p className="text-base font-semibold text-ink">{what} live on {c.app}</p>
        <p className="mt-0.5 text-sm text-ink-muted">{plan.subject}</p>
        <p className="mt-1 text-xs text-ink-muted">
          Deployed <span className="font-mono">{c.appliedCommit?.slice(0, 12)}</span>
          {c.status === "watching" && until && <> · fog is keeping an eye on it until {until}</>}
        </p>
      </div>
      {openURL && (
        <a href={openURL} target="_blank" rel="noreferrer" className={buttonClass("primary")}>
          {c.app === "fog" ? "Open fog" : `Open ${c.app}`}
          <ExternalLink aria-hidden />
        </a>
      )}
    </div>
  );
}
