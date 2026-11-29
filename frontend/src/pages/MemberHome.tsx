// A household member's home: the apps this fog lets them open, and how fog
// reaches them. There is no fog to administer from here — an app is where
// things happen, each on its own address.

import Badge from "../components/Badge";
import NotificationSettings from "../components/NotificationSettings";
import { shellIcon, shellLabel, useShell } from "../lib/shell";

const tile = "flex items-center gap-3 rounded-lg border border-veil-edge bg-veil px-4 py-3 text-sm text-ink transition-colors hover:bg-hover";

export default function MemberHome() {
  const apps = useShell();
  return (
    <div className="mx-auto max-w-2xl space-y-8 px-4 py-8 sm:px-6">
      <section className="space-y-3">
        <h1 className="text-sm font-semibold text-ink">Your apps</h1>
        <div className="grid gap-2 sm:grid-cols-2">
          {apps.map((a) => {
            const Icon = shellIcon(a.nav?.icon);
            return (
              <a key={a.app} href={a.nav?.url ?? a.url} target="_blank" rel="noreferrer" className={tile}>
                <Icon className="size-4 shrink-0 opacity-80" aria-hidden />
                <span className="flex-1">{shellLabel(a)}</span>
                <Badge count={a.nav?.badge ?? 0} label={`waiting in ${shellLabel(a)}`} />
              </a>
            );
          })}
        </div>
        {apps.length === 0 && <p className="text-sm text-ink-muted">No apps are shared with you yet.</p>}
        <p className="text-hint text-ink-muted">Each opens on its own address and signs you in with fog. Whoever runs this fog decides which apps you can use.</p>
      </section>

      <section className="space-y-3">
        <h2 className="text-sm font-semibold text-ink">How fog reaches you</h2>
        <NotificationSettings />
      </section>
    </div>
  );
}
