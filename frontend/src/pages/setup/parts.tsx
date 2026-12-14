// The pieces every setup screen is made of. They are a size up from the
// control plane's own (44px, not 32px): each screen asks one thing, once,
// often on a phone held next to the machine.

import type { InputHTMLAttributes, ReactNode } from "react";
import { Check, ChevronLeft } from "lucide-react";
import { Spinner } from "../../components/Async";

export function Head({ title, children }: { title: string; children?: ReactNode }) {
  return (
    <div className="shrink-0 space-y-2">
      <h1 className="text-balance text-[23px] font-bold leading-[1.2] tracking-[-.015em] text-ink md:text-[25px]">{title}</h1>
      {children && <p className="text-[15px] leading-normal text-ink-muted">{children}</p>}
    </div>
  );
}

const big =
  "inline-flex h-11 items-center justify-center gap-2 whitespace-nowrap rounded-lg px-5 text-[15px] font-semibold transition-colors disabled:cursor-not-allowed disabled:opacity-50";

// The buttons under the fields: what goes on, what skips, and beside them a
// word on what it comes to.
export function Actions({ label, busy, disabled, onSkip, skip = "Skip for now", note }: {
  label: string;
  /** What is being done, while it is. */
  busy?: string | false;
  disabled?: boolean;
  onSkip?: () => void;
  skip?: string;
  note?: string;
}) {
  return (
    <div className="flex shrink-0 flex-wrap items-center gap-2">
      <button type="submit" disabled={!!busy || disabled}
        className={`${big} flex-1 bg-accent text-accent-on hover:bg-accent-hover md:min-w-32 md:flex-none`}>
        {busy ? <><Spinner tone="border-accent-on" />{busy}</> : label}
      </button>
      {onSkip && (
        <button type="button" onClick={onSkip} disabled={!!busy} className={`${big} px-3 text-ink-muted hover:bg-hover hover:text-ink`}>
          {skip}
        </button>
      )}
      {note && <p className="basis-full text-hint text-ink-muted md:min-w-0 md:flex-1 md:basis-0 md:pl-2">{note}</p>}
    </div>
  );
}

export function Back({ onClick }: { onClick: () => void }) {
  return (
    <button type="button" aria-label="Back" onClick={onClick}
      className="absolute -left-3 -top-1 grid size-11 place-items-center rounded-lg text-ink-muted transition-colors hover:bg-hover hover:text-ink md:left-2 md:top-12 md:[@media(max-height:780px)]:top-7 md:[@media(max-height:740px)]:top-4">
      <ChevronLeft className="size-[18px]" />
    </button>
  );
}

export function TextField({ label, hint, className = "", ...input }: InputHTMLAttributes<HTMLInputElement> & { label: string; hint?: ReactNode }) {
  return (
    <div className={className}>
      <label className="block">
        <span className="mb-1.5 block text-sm font-medium text-ink">{label}</span>
        <input autoCapitalize="none" autoCorrect="off" spellCheck={false} {...input}
          className="h-11 w-full rounded-lg border border-edge bg-fog-950 px-3.5 text-[15px] text-ink placeholder-ink-faint outline-none transition-colors hover:border-edge-hover focus:border-accent focus:ring-[3px] focus:ring-accent/15" />
      </label>
      {hint && <p className="mt-2 text-hint text-ink-muted">{hint}</p>}
    </div>
  );
}

// One of a few, filling the width.
export function Choice<T extends string>({ label, options, value, onChange, fit }: {
  label: string;
  options: readonly { id: T; label: string }[];
  value: T | undefined;
  onChange: (id: T) => void;
  /** As wide as its words, rather than the column. */
  fit?: boolean;
}) {
  return (
    <div role="radiogroup" aria-label={label} className={`flex shrink-0 gap-1 rounded-[10px] bg-fog-800 p-1 ${fit ? "self-start" : ""}`}>
      {options.map((o) => (
        <button key={o.id} type="button" role="radio" aria-checked={value === o.id} onClick={() => onChange(o.id)}
          className={`h-9 whitespace-nowrap rounded-md text-sm font-medium transition-colors ${fit ? "px-4" : "flex-1 px-1.5"} ${
            value === o.id ? "bg-fog-950 text-accent ring-1 ring-edge" : "text-ink-muted hover:text-ink"
          }`}>
          {o.label}
        </button>
      ))}
    </div>
  );
}

export function Tick({ on }: { on: boolean }) {
  return (
    <span aria-hidden className={`grid size-[18px] shrink-0 place-items-center rounded-[5px] border ${on ? "border-accent bg-accent text-accent-on" : "border-edge text-transparent"}`}>
      <Check className="size-3" strokeWidth={3} />
    </span>
  );
}

// A thing to switch on: what it is, what it does, and at the right the
// icons of what it brings.
export function PickRow({ on, onToggle, title, blurb, icons, disabled }: {
  on: boolean;
  onToggle: () => void;
  title: string;
  blurb: string;
  icons: ReactNode;
  disabled?: boolean;
}) {
  return (
    <button type="button" role="checkbox" aria-checked={on} onClick={onToggle} disabled={disabled}
      className={`flex min-h-[60px] w-full shrink-0 items-center gap-3 px-3.5 py-2 [@media(max-height:740px)]:min-h-[52px] [@media(max-height:740px)]:py-1.5 text-left outline-none transition-colors focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-accent disabled:cursor-not-allowed disabled:opacity-60 ${
        on ? "bg-accent/10" : "hover:bg-hover"
      }`}>
      <Tick on={on} />
      <span className="min-w-0 flex-1">
        <span className="block text-[15px] font-semibold leading-[1.35] text-ink">{title}</span>
        <span className="block text-hint leading-[1.35] text-ink-muted">{blurb}</span>
      </span>
      <span className="flex shrink-0 gap-[5px]">{icons}</span>
    </button>
  );
}

// The window a long list scrolls in, so the page around it never does. The
// foot fades out, which is what says there is more.
export function ScrollBox({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="-mx-1 flex min-h-40 flex-1 basis-0 overflow-hidden rounded-[10px] border border-hair bg-fog-950 md:-mx-4">
      <div role="group" aria-label={label}
        className="min-w-0 flex-1 divide-y divide-hair overflow-y-auto overscroll-contain pb-5 [mask-image:linear-gradient(#000_calc(100%-40px),transparent)] [scrollbar-width:thin]">
        {children}
      </div>
    </div>
  );
}

export function Box({ children }: { children: ReactNode }) {
  return <div className="-mx-1 shrink-0 overflow-hidden rounded-[10px] border border-hair bg-fog-950 md:-mx-4">{children}</div>;
}

export const textLink =
  "text-ink underline decoration-edge-strong underline-offset-[3px] transition-colors hover:decoration-current";

export const sentence = (words: string[]) => (words.length < 2 ? words.join("") : `${words.slice(0, -1).join(", ")} and ${words[words.length - 1]}`);
