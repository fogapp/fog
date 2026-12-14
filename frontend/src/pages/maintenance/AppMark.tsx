// An app's icon and name on the Maintenance page. Fog is on this page as an
// app of its own, and wears its own mark in the same tile.

import AppIcon from "../../components/AppIcon";
import Logo from "../../components/Logo";
import { useCatalogEntry } from "../../lib/useAppData";

export const isFog = (app: string) => app === "fog";

export function AppMark({ app, size = 20 }: { app: string; size?: number }) {
  const { entry } = useCatalogEntry(app);
  if (isFog(app)) {
    return (
      <span
        aria-hidden
        className="inline-flex shrink-0 items-center justify-center rounded-[22%] border border-veil-edge bg-fog-800"
        style={{ width: size, height: size }}
      >
        <span className="inline-flex" style={{ height: Math.round(size * 0.5) }}>
          <Logo className="h-full" />
        </span>
      </span>
    );
  }
  return <AppIcon entry={entry} size={size} />;
}

// The icon with the app's name beside it.
export function AppName({ app, size = 20, className = "" }: { app: string; size?: number; className?: string }) {
  return (
    <span className={`inline-flex min-w-0 items-center gap-2 ${className}`}>
      <AppMark app={app} size={size} />
      <span className="truncate">{app}</span>
    </span>
  );
}
