// fog's push. A notification is fog's to word — or, for an app's, the app's
// (docs/notify-contract.md): a title, a line, and where tapping it goes.
// The payload never carries more than the person would want on a lock
// screen.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

// Where a tap may go: a path on fog, or an https page (an app's). fog
// vouched for whatever it sent; anything else falls back home.
function target(url) {
  if (typeof url !== "string") return "/";
  if (url.startsWith("/") && !url.startsWith("//")) return url;
  if (url.startsWith("https://")) return url;
  return "/";
}

self.addEventListener("push", (e) => {
  let p = {};
  try {
    p = e.data ? e.data.json() : {};
  } catch {
    p = {};
  }
  e.waitUntil(
    self.registration.showNotification(p.title || "fog", {
      body: p.body || "",
      tag: p.tag || "fog",
      renotify: true,
      icon: "/fog-192.png",
      badge: "/fog-192.png",
      data: { url: target(p.url) },
    }),
  );
});

self.addEventListener("notificationclick", (e) => {
  e.notification.close();
  const url = (e.notification.data && e.notification.data.url) || "/";
  e.waitUntil(
    self.clients.matchAll({ type: "window", includeUncontrolled: true }).then((list) => {
      // A page on fog goes to a tab already open on fog; an app's page
      // opens (or is found by the browser) on its own origin.
      if (url.startsWith("/")) {
        for (const c of list) {
          if (new URL(c.url).origin === self.location.origin && "focus" in c) {
            if ("navigate" in c) c.navigate(url);
            return c.focus();
          }
        }
      }
      return self.clients.openWindow(url);
    }),
  );
});
