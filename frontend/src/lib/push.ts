// Web Push for this browser (docs/notify-contract.md). Whether a browser is
// subscribed is a fact about the browser, read from it; fog only keeps the
// subscription so it knows where to send. The subscription goes with the
// session that made it, so the page files it again on every load
// (resyncPush): signing back in is all it takes to hear from fog again.

import { del, get, put } from "../api";

export type PushState = "unsupported" | "checking" | "off" | "on" | "denied";

const WORKER = "/sw.js";

function supported(): boolean {
  return "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
}

// The VAPID key arrives base64url; the browser wants its bytes.
function keyBytes(s: string): Uint8Array<ArrayBuffer> {
  const b64 = s.replace(/-/g, "+").replace(/_/g, "/");
  const raw = atob(b64 + "=".repeat((4 - (b64.length % 4)) % 4));
  const out = new Uint8Array(new ArrayBuffer(raw.length));
  for (let i = 0; i < raw.length; i++) out[i] = raw.charCodeAt(i);
  return out;
}

async function subscription(): Promise<PushSubscription | null> {
  const reg = await navigator.serviceWorker.getRegistration(WORKER);
  return (await reg?.pushManager.getSubscription()) ?? null;
}

function file(sub: PushSubscription): Promise<unknown> {
  const json = sub.toJSON();
  if (!json.endpoint || !json.keys?.p256dh || !json.keys?.auth) throw new Error("the browser returned an incomplete subscription");
  return put("/api/push/subscription", { endpoint: json.endpoint, keys: { p256dh: json.keys.p256dh, auth: json.keys.auth } });
}

export async function pushState(): Promise<PushState> {
  if (!supported()) return "unsupported";
  if (Notification.permission === "denied") return "denied";
  try {
    return (await subscription()) ? "on" : "off";
  } catch {
    return "off";
  }
}

// enablePush asks the browser's leave, subscribes it, and files the
// subscription with fog. It answers the state the browser ended in.
export async function enablePush(): Promise<PushState> {
  const perm = await Notification.requestPermission();
  if (perm !== "granted") return perm === "denied" ? "denied" : "off";
  const reg = await navigator.serviceWorker.register(WORKER);
  await navigator.serviceWorker.ready;
  const { publicKey } = await get<{ publicKey: string }>("/api/push/vapid");
  await file(await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(publicKey) }));
  return "on";
}

export async function disablePush(): Promise<PushState> {
  const sub = await subscription();
  if (sub) {
    await del(`/api/push/subscription?endpoint=${encodeURIComponent(sub.endpoint)}`);
    await sub.unsubscribe();
  }
  return "off";
}

// resyncPush files this browser's subscription again, quietly: fog dropped
// it if the session that made it ended.
export async function resyncPush(): Promise<void> {
  try {
    if (!supported() || Notification.permission !== "granted") return;
    const sub = await subscription();
    if (sub) await file(sub);
  } catch {
    // Not signed in, or offline: the next load tries again.
  }
}
