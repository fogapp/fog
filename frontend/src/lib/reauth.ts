// Confirming it's you, part way through something. Fog asks for a fresh
// proof before a credential changes (409 reauth_required). The person is
// sent to /confirm and back, which loads this page anew, so what they were
// doing is written down first: without that they come back to a page that
// looks as it did before they began, with nothing done and nothing said.

import { ApiError } from "../api";

const KEY = "fog.confirming";
// As long as the proof stands (credentialProofAge).
const STANDS = 10 * 60_000;

interface Confirming {
  /** The page it was on. */
  path: string;
  at: number;
  /** What to carry on with there, and what it needs; none is only told. */
  act?: string;
  data?: string;
  /** They confirmed, and didn't just come back. */
  confirmed?: boolean;
}

// sessionStorage: this tab's, at this address, and gone with it.
function read(): Confirming | undefined {
  try {
    return JSON.parse(sessionStorage.getItem(KEY) ?? "null") ?? undefined;
  } catch {
    return undefined;
  }
}

function write(c: Confirming | undefined) {
  try {
    if (c) sessionStorage.setItem(KEY, JSON.stringify(c));
    else sessionStorage.removeItem(KEY);
  } catch {
    // Storage is off: they press the button again.
  }
}

// confirmFirst sends the person to confirm it's them when fog asks for it,
// and back to this page after. Reports whether it did. What can safely
// carry on by itself is named in then, for resumed to find.
export function confirmFirst(e: unknown, what = "This change", then?: { act: string; data?: string }): boolean {
  // fog's own ApiError, or anything shaped like it.
  const err = e as { status?: number; code?: string; body?: { code?: string } } | null;
  const asked = e instanceof ApiError || (err !== null && typeof err === "object" && "status" in err);
  if (asked && err?.status === 409 && (err.code === "reauth_required" || err.body?.code === "reauth_required")) {
    write({ path: window.location.pathname, at: Date.now(), ...then });
    const back = window.location.pathname + window.location.search;
    window.location.href = `/confirm?${new URLSearchParams({ next: back, app: what })}`;
    return true;
  }
  return false;
}

// For the confirm page, once the proof was taken.
export function markConfirmed() {
  const c = read();
  if (c) write({ ...c, confirmed: true });
}

function take(act: string | undefined): Confirming | undefined {
  const c = read();
  if (!c?.confirmed || c.act !== act || c.path !== window.location.pathname) return undefined;
  write(undefined);
  return Date.now() - c.at < STANDS ? c : undefined;
}

// resumed answers, once, that act was interrupted here and may carry on,
// with what it was given.
export const resumed = (act: string): { data?: string } | undefined => take(act);

// confirmedOnly answers, once, that something was interrupted here that is
// the person's to press again: a removal, or a change to someone else.
export const confirmedOnly = (): boolean => take(undefined) !== undefined;
