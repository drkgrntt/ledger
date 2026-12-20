// Invoice pages. Everything works without this; it adds line buttons and
// confirmations.
(function () {
  var lines = document.getElementById("invoice-lines");
  var template = document.getElementById("invoice-line-template");

  function showRemove(root) {
    root.querySelectorAll("[data-remove-line]").forEach(function (b) { b.hidden = false; });
  }

  if (lines && template) {
    showRemove(lines);
    var add = document.querySelector("[data-add-line]");
    add.hidden = false;
    add.addEventListener("click", function () {
      var row = template.content.cloneNode(true);
      showRemove(row);
      lines.appendChild(row);
      lines.lastElementChild.querySelector("textarea").focus();
    });
    lines.addEventListener("click", function (e) {
      if (e.target.closest("[data-remove-line]")) e.target.closest("[data-line]").remove();
    });
  }

  document.addEventListener("submit", function (e) {
    var message = e.target.getAttribute("data-confirm");
    if (message && !window.confirm(message)) e.preventDefault();

    // A double click would record the same payment twice.
    var action = e.target.getAttribute("action") || "";
    if (!e.defaultPrevented && /\/payments$/.test(action)) {
      if (e.target.dataset.sent) e.preventDefault();
      e.target.dataset.sent = "1";
    }
  });
  // Coming back with the Back button restores the page as it was left.
  window.addEventListener("pageshow", function () {
    document.querySelectorAll("form[data-sent]").forEach(function (f) { delete f.dataset.sent; });
  });
})();
