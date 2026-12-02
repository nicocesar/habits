// Fills the browser's IANA time zone into sign-up's hidden field and
// suggests zones in Settings. Without JS, sign-up uses UTC.
(function () {
  let tz = "";
  try { tz = Intl.DateTimeFormat().resolvedOptions().timeZone || ""; } catch (_) {}
  document.querySelectorAll("[data-tz]").forEach((el) => { if (tz) el.value = tz; });
  const list = document.getElementById("tzs");
  if (list && Intl.supportedValuesOf) {
    for (const z of Intl.supportedValuesOf("timeZone")) {
      const o = document.createElement("option");
      o.value = z;
      list.appendChild(o);
    }
  }
})();
