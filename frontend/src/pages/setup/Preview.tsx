// Fog itself, drawn small beside the question: each answer shows up in it
// as it is typed. A picture, not the app, so it is hidden from readers and
// takes no clicks; what it says is said in words elsewhere on the screen.

import type { ReactNode } from "react";
import { Bell, FolderClosed, House, Inbox, LayoutGrid, Lock, Settings } from "lucide-react";
import type { CatalogEntry, SetupGuideApp } from "../../api";
import AppIcon from "../../components/AppIcon";
import Logo from "../../components/Logo";

export interface PreviewApp {
  entry: CatalogEntry;
  /** Titles of the apps that only help this one, shown on its row. */
  helpers: string[];
  state?: SetupGuideApp["state"];
}

const WORDS: Record<SetupGuideApp["state"], string> = {
  waiting: "Waiting",
  installing: "Installing",
  running: "Running",
  failed: "Couldn't install",
  review: "Needs your approval",
};

// Where the eye goes on each screen: the whole window, or a corner of it
// brought closer.
const ZOOM = { all: "", top: "scale-150", me: "-translate-y-[216px] scale-[1.4]" };

export default function Preview({ name, address, secure, handle, apps, zoom, point }: {
  name: string;
  address: string;
  secure: boolean;
  handle: string;
  apps: PreviewApp[];
  zoom: keyof typeof ZOOM;
  point?: "name" | "address" | "me";
}) {
  const many = apps.length > 8;
  const ring = (on: boolean) =>
    `outline-2 transition-[outline-color,box-shadow] duration-300 ${on ? "shadow-[0_0_0_6px_color-mix(in_oklab,var(--color-accent)_20%,transparent)] outline-accent" : "outline-transparent"}`;
  const dot = (a: PreviewApp) =>
    `size-1.5 shrink-0 rounded-full transition-colors ${a.state === "running" ? "bg-accent" : a.state === "failed" || a.state === "review" ? "bg-warn" : "bg-fog-700 ring-1 ring-edge"}`;
  return (
    <div aria-hidden className="pointer-events-none relative hidden select-none overflow-hidden border-l border-hair bg-[color-mix(in_oklab,var(--color-fog-950)_91%,var(--color-ink))] md:block">
      <div className={`absolute left-11 top-13 flex h-[540px] w-[800px] origin-top-left flex-col overflow-hidden rounded-xl border border-edge bg-fog-950 text-[13px] leading-[1.3] text-ink transition-transform duration-500 ease-out motion-reduce:transition-none ${ZOOM[zoom]}`}>
        <div className="flex h-[46px] shrink-0 items-center gap-3 border-b border-hair bg-[color-mix(in_oklab,var(--color-fog-950)_94%,var(--color-ink))] px-3">
          <span className={`flex h-7 items-center gap-1.5 whitespace-nowrap rounded-[7px] bg-fog-950 px-2.5 font-medium ${ring(point === "name")}`}>
            <Logo className="h-[11px]" />
            {name ? `${name} | Fog` : "Fog"}
          </span>
          <span className={`flex h-7 min-w-[170px] items-center gap-1.5 whitespace-nowrap rounded-[7px] bg-fog-950 px-2.5 text-[12.5px] ${ring(point === "address")}`}>
            {secure && <Lock className="size-3" />}
            {address}
          </span>
        </div>
        <div className="flex min-h-0 flex-1">
          <div className="flex w-[184px] shrink-0 flex-col border-r border-hair px-2 py-2.5">
            <div className="flex h-8 shrink-0 items-center gap-2 px-2 pb-1 text-[14.5px] font-semibold"><Logo className="h-[15px]" />fog</div>
            <NavRow icon={<House />} on>Home</NavRow>
            <NavRow icon={<Inbox />}>Inbox</NavRow>
            <NavRow icon={<FolderClosed />}>Drive</NavRow>
            <div className="h-2 shrink-0" />
            <NavRow icon={<LayoutGrid />}>Apps</NavRow>
            <div className={`min-h-0 flex-1 overflow-hidden ${many ? "[mask-image:linear-gradient(#000_84%,transparent)]" : ""}`}>
              {apps.map((a) => (
                <span key={a.entry.id} className={`flex items-center gap-2 whitespace-nowrap pl-[30px] text-ink-muted ${many ? "h-[21px] text-xs" : "h-[26px]"}`}>
                  <span className={dot(a)} />{a.entry.title}
                </span>
              ))}
            </div>
            <div className="flex h-9 shrink-0 items-center gap-2.5 px-1.5 text-ink-muted [&>svg]:size-[15px]">
              <span className={`grid size-[26px] shrink-0 place-items-center rounded-full bg-fog-800 text-xs font-semibold text-ink ${ring(point === "me")}`}>
                {(handle[0] ?? "?").toUpperCase()}
              </span>
              <span className="flex-1 truncate font-medium text-ink">{handle || "you"}</span>
              <Bell /><Settings />
            </div>
          </div>
          <div className="flex min-w-0 flex-1 flex-col">
            <div className="flex shrink-0 divide-x divide-hair border-b border-hair">
              {["CPU", "Memory", "Disk", "Load"].map((m) => (
                <span key={m} className="flex-1 px-4 pb-3.5 pt-3 text-[10.5px] font-medium uppercase tracking-[.02em] text-ink-muted">
                  {m}<span className="mt-2 block h-[13px] w-11 rounded bg-fog-800" />
                </span>
              ))}
            </div>
            <p className="shrink-0 px-4 pb-2.5 pt-4 text-[14.5px] font-semibold">Apps</p>
            <div className="min-h-0 flex-1 overflow-hidden [mask-image:linear-gradient(#000_82%,transparent)]">
              {apps.length === 0
                ? [110, 84, 128, 96].map((w) => (
                    <div key={w} className="flex h-[42px] items-center gap-2.5 border-t border-hair px-4">
                      <span className="size-6 rounded-md bg-fog-800" /><span className="h-[9px] rounded bg-fog-800" style={{ width: w }} />
                    </div>
                  ))
                : apps.map((a) => (
                    <div key={a.entry.id} className={`flex items-center gap-2.5 whitespace-nowrap border-t border-hair px-4 ${many ? "h-[30px]" : "h-[42px]"}`}>
                      <AppIcon entry={a.entry} size={many ? 20 : 24} className={`transition-opacity ${a.state === "running" ? "" : "opacity-55"}`} />
                      <span className="w-[190px] truncate font-medium">
                        {a.entry.title}
                        {a.helpers.length > 0 && <span className="font-normal text-ink-muted"> with {a.helpers.join(", ")}</span>}
                      </span>
                      <span className={dot(a)} />
                      <span className="text-ink-muted">{a.state ? WORDS[a.state] : "Ready to install"}</span>
                    </div>
                  ))}
            </div>
          </div>
        </div>
      </div>
    </div>
  );
}

function NavRow({ icon, on, children }: { icon: ReactNode; on?: boolean; children: ReactNode }) {
  return (
    <span className={`flex h-7 shrink-0 items-center gap-2 rounded-md px-2 [&>svg]:size-[15px] ${on ? "bg-accent/10 font-medium text-accent" : "text-ink-muted"}`}>
      {icon}{children}
    </span>
  );
}
