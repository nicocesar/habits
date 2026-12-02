// Turning reminders on for this device: register the service worker,
// ask for permission (only on a click — browsers require a gesture),
// subscribe with the server's VAPID key and post the subscription to
// /push/subscribe. The Today page's banner appears only when this
// browser could subscribe but hasn't. Without JS, nothing here runs and
// every page still works; only reminders need it.
(function () {
  const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
  const buttons = document.querySelectorAll("[data-push-enable]");
  const msgs = document.querySelectorAll("[data-push-msg]");
  const banner = document.querySelector("[data-push-banner]");
  const say = (t) => msgs.forEach((m) => (m.textContent = t));

  function keyBytes(b64) {
    const pad = "=".repeat((4 - (b64.length % 4)) % 4);
    const raw = atob((b64 + pad).replace(/-/g, "+").replace(/_/g, "/"));
    return Uint8Array.from(raw, (c) => c.charCodeAt(0));
  }

  function label() {
    const ua = navigator.userAgent;
    const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "Browser";
    const os = /iPhone|iPad/.test(ua) ? "iOS" : /Android/.test(ua) ? "Android" : /Mac OS X/.test(ua) ? "macOS" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "";
    return os ? browser + " on " + os : browser;
  }

  async function enable(vapid) {
    if (!supported) {
      say(/iPhone|iPad/.test(navigator.userAgent)
        ? "Add this site to your Home Screen and open it from there to allow notifications."
        : "This browser can't receive push notifications.");
      return;
    }
    say("Asking…");
    const perm = await Notification.requestPermission();
    if (perm !== "granted") {
      say("Notifications are blocked for this site. Allow them in the browser's site settings, then try again.");
      return;
    }
    const reg = await navigator.serviceWorker.register("/sw.js");
    await navigator.serviceWorker.ready;
    let sub = await reg.pushManager.getSubscription();
    if (!sub) {
      sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(vapid) });
    }
    const resp = await fetch("/push/subscribe", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      body: JSON.stringify({ subscription: sub.toJSON(), label: label() }),
    });
    if (!resp.ok) {
      say("The server refused: " + (await resp.text()));
      return;
    }
    say("Reminders are on for this device.");
    if (banner) banner.hidden = true;
    if (location.pathname === "/settings") setTimeout(() => location.reload(), 600);
  }

  buttons.forEach((b) => b.addEventListener("click", (e) => {
    e.preventDefault();
    enable(b.dataset.vapid).catch((err) => say("Couldn't turn reminders on: " + err.message));
  }));

  // Keep the worker registered, and show the banner if this browser
  // isn't subscribed yet.
  if (supported) {
    navigator.serviceWorker.register("/sw.js").then(async (reg) => {
      const sub = await reg.pushManager.getSubscription();
      if (banner && (!sub || Notification.permission !== "granted")) banner.hidden = false;
    }).catch(() => {});
  }
})();
