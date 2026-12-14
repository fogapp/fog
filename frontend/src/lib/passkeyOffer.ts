// Offering a passkey to someone who signs in with a password. An app that
// asks for a passkey takes the password of whoever has none
// (docs/signin-contract.md, "Asking for a passkey"), so nobody has to make
// one; signing in is where it is worth suggesting.

import type { PersonMe } from "../api";
import { passkeysSupported } from "./webauthn";

// Whether this person could make their first passkey here and now.
export const couldAddPasskey = (me: PersonMe | undefined): boolean =>
  !!me && me.passkeysAvailable && passkeysSupported() && !me.credentials.some((c) => c.kind === "passkey");

// "Not now" holds in this browser. The link on an app's sign-in page and
// Settings › Your sign-in still offer it.
const KEY = "fog.passkey-offer";

export function offerDeclined(): boolean {
  try {
    return localStorage.getItem(KEY) === "declined";
  } catch {
    return false;
  }
}

export function declineOffer() {
  try {
    localStorage.setItem(KEY, "declined");
  } catch {
    // Storage is off: it is offered again next time.
  }
}

// What went wrong making one. A prompt the person closed comes as an error
// whose own words are no help to them.
export const passkeyTrouble = (e: unknown): unknown =>
  e instanceof DOMException && e.name === "NotAllowedError" ? new Error("No passkey was made. Try again when you're ready.") : e;
