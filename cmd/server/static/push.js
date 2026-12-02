// Reminders on this device. On load it works out where this browser
// stands — unsupported, blocked, on (subscribed and known to the server),
// or not yet — and shows that instead of always offering "Turn on". A
// browser that is subscribed and allowed but unknown to the server (a new
// account, a cleared device) is re-registered silently: no prompt needed.
// Turning on asks for permission only on a click, as browsers require.
// Without JS nothing here runs and every page still works.
(function () {
  const ua = navigator.userAgent;
  const isIOS = /iPhone|iPad/.test(ua);
  const isAndroid = /Android/.test(ua);
  const supported = "serviceWorker" in navigator && "PushManager" in window && "Notification" in window;
  const buttons = document.querySelectorAll("[data-push-enable]");
  const msgs = document.querySelectorAll("[data-push-msg]");
  const banner = document.querySelector("[data-push-banner]");
  const state = document.querySelector("[data-push-state]");
  const arrived = document.querySelector("[data-push-arrived]");
  const keyHolder = state || banner;
  const known = new Set(((keyHolder && keyHolder.dataset.pushKeys) || "").split(/\s+/).filter(Boolean));
  const say = (t) => msgs.forEach((m) => (m.textContent = t));

  document.querySelectorAll("[data-ios-only]").forEach((el) => (el.hidden = !isIOS));
  document.querySelectorAll("[data-android-only]").forEach((el) => (el.hidden = !isAndroid));

  function show(which) {
    if (!state) return;
    state.querySelectorAll("[data-push-show]").forEach((el) => (el.hidden = el.dataset.pushShow !== which));
    buttons.forEach((b) => (b.hidden = which === "on" || which === "blocked"));
  }

  function keyBytes(b64) {
    const pad = "=".repeat((4 - (b64.length % 4)) % 4);
    const raw = atob((b64 + pad).replace(/-/g, "+").replace(/_/g, "/"));
    return Uint8Array.from(raw, (c) => c.charCodeAt(0));
  }

  // The server's key for a subscription: hex of SHA-256(endpoint), 12 bytes.
  async function subKey(endpoint) {
    const h = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(endpoint));
    return Array.from(new Uint8Array(h).slice(0, 12), (b) => b.toString(16).padStart(2, "0")).join("");
  }

  function label() {
    const browser = /Edg\//.test(ua) ? "Edge" : /Firefox\//.test(ua) ? "Firefox" : /Chrome\//.test(ua) ? "Chrome" : /Safari\//.test(ua) ? "Safari" : "Browser";
    const os = isIOS ? "iOS" : isAndroid ? "Android" : /Mac OS X/.test(ua) ? "macOS" : /Windows/.test(ua) ? "Windows" : /Linux/.test(ua) ? "Linux" : "";
    return os ? browser + " on " + os : browser;
  }

  async function register(sub) {
    const resp = await fetch("/push/subscribe", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      credentials: "same-origin",
      body: JSON.stringify({ subscription: sub.toJSON(), label: label() }),
    });
    if (!resp.ok) throw new Error(await resp.text());
  }

  function markHere(key) {
    document.querySelectorAll("[data-device]").forEach((li) => {
      const here = li.dataset.device === key;
      li.classList.toggle("here", here);
      const tag = li.querySelector(".here");
      if (tag) tag.hidden = !here;
    });
  }

  async function enable(vapid) {
    if (!supported) {
      say(isIOS ? "Add this site to your Home Screen and open it from there to allow notifications."
                : "This browser can't receive push notifications.");
      return;
    }
    say("Asking…");
    const perm = await Notification.requestPermission();
    if (perm !== "granted") {
      show("blocked");
      say("");
      return;
    }
    const reg = await navigator.serviceWorker.register("/sw.js", { updateViaCache: "none" });
    await navigator.serviceWorker.ready;
    let sub = await reg.pushManager.getSubscription();
    if (!sub) sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: keyBytes(vapid) });
    await register(sub);
    say("");
    if (banner) banner.hidden = true;
    if (state) location.reload(); // the device list now includes it
  }

  buttons.forEach((b) => b.addEventListener("click", (e) => {
    e.preventDefault();
    enable(b.dataset.vapid).catch((err) => say("Couldn't turn reminders on: " + err.message));
  }));

  // Where does this browser stand?
  async function check() {
    if (!supported) {
      if (state) say(isIOS ? "Add this site to your Home Screen and open it from there to allow notifications." : "This browser can't receive push notifications.");
      buttons.forEach((b) => (b.hidden = true));
      return;
    }
    if (Notification.permission === "denied") {
      show("blocked");
      if (banner) banner.hidden = true;
      return;
    }
    const reg = await navigator.serviceWorker.register("/sw.js", { updateViaCache: "none" });
    const sub = await reg.pushManager.getSubscription();
    if (!sub || Notification.permission !== "granted") {
      show("unknown");
      if (banner) banner.hidden = false;
      return;
    }
    const key = await subKey(sub.endpoint);
    if (!known.has(key)) {
      await register(sub); // allowed and subscribed: no need to ask again
      known.add(key);
      if (state) { location.reload(); return; }
    }
    show("on");
    markHere(key);
    if (banner) banner.hidden = true;
  }
  check().catch((err) => say("Couldn't check reminders: " + err.message));

  // Reports from the service worker about pushes it received.
  if (supported && arrived) {
    navigator.serviceWorker.addEventListener("message", (e) => {
      const m = e.data || {};
      if (m.type !== "push-received") return;
      const t = new Date(m.at).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit", second: "2-digit" });
      arrived.textContent = m.shown
        ? "✓ This browser received a push at " + t + " and asked the system to show it. If no notification appeared, the operating system is hiding it" + (isAndroid ? " — see the Android note below." : ".")
        : "This browser received a push at " + t + " but couldn't show it: " + m.error;
    });
  }
})();
