"use strict";
// Progressive enhancement only: every page works without this file.
(function () {
  function text(ms) {
    var s = Math.round(ms / 1000);
    if (s <= 0) return "now";
    if (s >= 3600) return "in " + Math.floor(s / 3600) + " h " + Math.floor((s % 3600) / 60) + " min";
    if (s >= 60) return "in " + Math.floor(s / 60) + " min " + (s % 60) + " s";
    return "in " + s + " s";
  }
  function tick() {
    var list = document.querySelectorAll("[data-countdown]");
    for (var i = 0; i < list.length; i++) {
      var t = Date.parse(list[i].getAttribute("datetime"));
      if (!isNaN(t)) list[i].textContent = text(t - Date.now());
    }
  }
  tick();
  setInterval(tick, 1000);
  if (location.pathname === "/inbox") {
    setInterval(function () {
      var a = document.activeElement;
      if (a && /^(INPUT|SELECT|TEXTAREA)$/.test(a.tagName)) return; // never reload under someone typing
      location.reload();
    }, 15000);
  }
})();
