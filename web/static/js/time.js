// Time pages: ticking clock, project picker narrowing and delete confirmation.
(function () {
  "use strict";

  document.querySelectorAll("[data-time-elapsed]").forEach(function (el) {
    // Count from the server's elapsed value, so a wrong device clock only
    // matters if it jumps while the page is open.
    var base = Number(el.getAttribute("data-time-elapsed"));
    var loaded = Date.now();
    function pad(n) { return (n < 10 ? "0" : "") + n; }
    function tick() {
      var s = base + Math.max(0, Math.floor((Date.now() - loaded) / 1000));
      el.textContent = pad(Math.floor(s / 3600)) + ":" + pad(Math.floor(s / 60) % 60) + ":" + pad(s % 60);
    }
    setInterval(tick, 1000);
  });

  document.querySelectorAll("[data-time-client]").forEach(function (client) {
    var project = client.form.querySelector("[data-time-project]");
    if (!project) return;
    var all = Array.prototype.slice.call(project.options, 1);
    // Options are removed, not hidden: iOS ignores hidden options.
    function narrow() {
      var chosen = project.value;
      all.forEach(function (o) { o.remove(); });
      all.forEach(function (o) {
        if (o.getAttribute("data-client") === client.value) project.add(o);
      });
      project.value = chosen;
      if (project.selectedIndex < 0) project.value = "";
    }
    client.addEventListener("change", narrow);
    narrow();
  });

  document.querySelectorAll("form[data-time-confirm]").forEach(function (form) {
    form.addEventListener("submit", function (e) {
      if (!window.confirm(form.getAttribute("data-time-confirm"))) e.preventDefault();
    });
  });
})();
