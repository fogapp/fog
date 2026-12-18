// What the three Away access tabs are built from: the marks of the services
// they lean on, the line a check is reported on, the verdict that opens a
// tab, and the little road from a phone to the house that each method draws
// differently.

import type { ReactNode } from "react";
import { House, Smartphone } from "lucide-react";
import { SectionHead } from "../../../components/Section";

export type Tone = "ok" | "warn" | "idle";

// Simple Icons' paths (CC0), drawn in the current text colour like every
// other provider mark in fog (components/ProviderIcon).
const TAILSCALE =
  "M24 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0zm-9 9a3 3 0 1 1-6 0 3 3 0 0 1 6 0zm0-9a3 3 0 1 1-6 0 3 3 0 0 1 6 0zm6-6a3 3 0 1 1 0-6 3 3 0 0 1 0 6zm0-.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM3 24a3 3 0 1 1 0-6 3 3 0 0 1 0 6zm0-.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zm18 .5a3 3 0 1 1 0-6 3 3 0 0 1 0 6zm0-.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM6 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0zm9-9a3 3 0 1 1-6 0 3 3 0 0 1 6 0zm-3 2.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5zM6 3a3 3 0 1 1-6 0 3 3 0 0 1 6 0zM3 5.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5z";
const CLOUDFLARE =
  "M16.5088 16.8447c.1475-.5068.0908-.9707-.1553-1.3154-.2246-.3164-.6045-.499-1.0615-.5205l-8.6592-.1123a.1559.1559 0 0 1-.1333-.0713c-.0283-.042-.0351-.0986-.021-.1553.0278-.084.1123-.1484.2036-.1562l8.7359-.1123c1.0351-.0489 2.1601-.8868 2.5537-1.9136l.499-1.3013c.0215-.0561.0293-.1128.0147-.168-.5625-2.5463-2.835-4.4453-5.5499-4.4453-2.5039 0-4.6284 1.6177-5.3876 3.8614-.4927-.3658-1.1187-.5625-1.794-.499-1.2026.119-2.1665 1.083-2.2861 2.2856-.0283.31-.0069.6128.0635.894C1.5683 13.171 0 14.7754 0 16.752c0 .1748.0142.3515.0352.5273.0141.083.0844.1475.1689.1475h15.9814c.0909 0 .1758-.0645.2032-.1553l.12-.4268zm2.7568-5.5634c-.0771 0-.1611 0-.2383.0112-.0566 0-.1054.0415-.127.0976l-.3378 1.1744c-.1475.5068-.0918.9707.1543 1.3164.2256.3164.6055.498 1.0625.5195l1.8437.1133c.0557 0 .1055.0263.1329.0703.0283.043.0351.1074.0214.1562-.0283.084-.1132.1485-.204.1553l-1.921.1123c-1.041.0488-2.1582.8867-2.5527 1.914l-.1406.3585c-.0283.0713.0215.1416.0986.1416h6.5977c.0771 0 .1474-.0489.169-.126.1122-.4082.1757-.837.1757-1.2803 0-2.6025-2.125-4.727-4.7344-4.727";

type IconProps = { className?: string; "aria-hidden"?: boolean };

function Mark({ d, className = "size-4" }: { d: string; className?: string }) {
  return (
    <svg viewBox="0 0 24 24" className={className} fill="currentColor" aria-hidden="true">
      <path d={d} />
    </svg>
  );
}

export function TailscaleLogo({ className }: IconProps) {
  return <Mark d={TAILSCALE} className={className} />;
}

export function CloudflareLogo({ className }: IconProps) {
  return <Mark d={CLOUDFLARE} className={className} />;
}

// The road a request takes from a phone somewhere else to the house, with
// what it passes through in the middle.
export function Road({ via }: { via: ReactNode }) {
  return (
    <div className="flex items-center gap-2 text-ink-muted" aria-hidden>
      <Smartphone className="size-4 shrink-0" />
      <span className="h-px min-w-3 flex-1 border-t border-dashed border-edge-hover" />
      <span className="flex shrink-0 items-center gap-1.5 rounded-full border border-edge bg-veil px-2 py-0.5 text-xs text-ink">
        {via}
      </span>
      <span className="h-px min-w-3 flex-1 border-t border-dashed border-edge-hover" />
      <House className="size-4 shrink-0" />
    </div>
  );
}

// The answer a tab opens with: does this way in work as it stands?
export function Verdict({ tone, title, children }: { tone: Tone; title: ReactNode; children?: ReactNode }) {
  const [edge, dot, text] =
    tone === "ok"
      ? ["border-accent/30 bg-accent/5", "bg-accent", "text-accent"]
      : tone === "warn"
        ? ["border-warn/40 bg-warn/5", "bg-warn", "text-warn"]
        : ["border-edge bg-veil", "bg-fog-600", "text-ink"];
  return (
    <div className={`rounded-lg border p-4 ${edge}`}>
      <p className={`flex items-start gap-2 text-sm font-semibold ${text}`}>
        <span className={`mt-1.5 h-2 w-2 shrink-0 rounded-full ${dot}`} aria-hidden />
        {title}
      </p>
      {children && <div className="mt-1 pl-4 text-sm text-ink-muted">{children}</div>}
    </div>
  );
}

// One fact fog established, and what to do about it when it isn't good.
export function Check({ state, text, detail }: { state: Tone | "bad"; text: ReactNode; detail?: ReactNode }) {
  const mark = state === "ok" ? "✓" : state === "bad" ? "✗" : state === "warn" ? "⚠" : "◌";
  const tone = state === "ok" ? "text-accent" : state === "idle" ? "text-ink-muted" : "text-warn";
  return (
    <li className="flex items-start gap-2">
      <span className={`w-4 shrink-0 text-center ${tone}`} aria-hidden>{mark}</span>
      <span className="min-w-0 text-ink">
        {text}
        {detail && <span className="mt-0.5 block text-xs text-ink-muted">{detail}</span>}
      </span>
    </li>
  );
}

export function Checks({ children }: { children: ReactNode }) {
  return <ul className="space-y-2 text-sm">{children}</ul>;
}

// The three parts every tab has, in the same order: how it stands, what it
// needs from you, how to prove it.
export function Part({ title, description, children }: { title: string; description?: ReactNode; children: ReactNode }) {
  return (
    <section className="space-y-4">
      <h3 className="m-0">
        <SectionHead title={title} description={description} />
      </h3>
      {children}
    </section>
  );
}

// A link out to a provider's console, wearing a button.
export function OutLink({ href, children, className }: { href: string; children: ReactNode; className: string }) {
  return (
    <a href={href} target="_blank" rel="noreferrer" className={className}>
      {children}
    </a>
  );
}

export const mono = "font-mono text-ink-muted";
