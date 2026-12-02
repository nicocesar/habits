// The service worker: shows reminder pushes and opens the day they ask
// about when tapped. Served at /sw.js so its scope is the whole site.
// The payload is habit.Push: {title, body, url, tag, test}. After showing
// (or failing to show) a push, it tells any open page, so Settings can
// say "this browser received it" apart from "the system displayed it".
self.addEventListener("install", () => self.skipWaiting());
self.addEventListener("activate", (e) => e.waitUntil(self.clients.claim()));

async function report(msg) {
  const wins = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  wins.forEach((w) => w.postMessage(Object.assign({ type: "push-received", at: Date.now() }, msg)));
}

self.addEventListener("push", (event) => {
  let p = { title: "Habits", body: "", url: "/" };
  try { p = Object.assign(p, event.data.json()); } catch (_) {}
  const opts = {
    body: p.body,
    tag: p.tag || undefined,
    renotify: !!p.tag,
    icon: "/static/icon-192.png",
    data: { url: p.url },
  };
  event.waitUntil(
    self.registration.showNotification(p.title, opts)
      .then(() => report({ test: p.test || "", shown: true }))
      .catch((err) => report({ test: p.test || "", shown: false, error: String(err && err.message || err) }))
  );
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
