// The service worker: shows reminder pushes and opens the day they ask
// about when tapped. Served at /sw.js so its scope is the whole site.
// The payload is habit.Push: {title, body, url, tag}.
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

self.addEventListener("push", (event) => {
  let p = { title: "Habits", body: "", url: "/" };
  try { p = Object.assign(p, event.data.json()); } catch (_) {}
  event.waitUntil(self.registration.showNotification(p.title, {
    body: p.body,
    tag: p.tag || undefined,
    renotify: !!p.tag,
    icon: "/static/icon-192.png",
    badge: "/static/icon-192.png",
    data: { url: p.url },
  }));
});

self.addEventListener("notificationclick", (event) => {
  event.notification.close();
  const url = new URL((event.notification.data && event.notification.data.url) || "/", self.location.origin).href;
  event.waitUntil((async () => {
    const wins = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
    for (const w of wins) {
      if ("navigate" in w) {
        await w.focus();
        return w.navigate(url);
      }
    }
    return self.clients.openWindow(url);
  })());
});
