// goserve demo SPA: tiny hash router + calls through the API gateway.
(function () {
  "use strict";

  var routes = {
    home: { title: "Home", text: "This page is served by goserve. Change the hash to trigger client-side routing." },
    about: { title: "About", text: "The SPA is served from a pluggable backend (local dir, S3, GCS or a proxy FQDN)." },
    gateway: { title: "Gateway", text: "Paths under /api/* are forwarded by the gateway to internal services." },
  };

  function currentPage() {
    var m = /^#\/([a-z]+)/.exec(location.hash);
    return m ? m[1] : "home";
  }

  function render() {
    var page = routes[currentPage()] || routes.home;
    document.getElementById("page-title").textContent = page.title;
    document.getElementById("page-text").textContent = page.text;
  }

  async function show(out, res) {
    var text = await res.text();
    try {
      text = JSON.stringify(JSON.parse(text), null, 2);
    } catch (_) {}
    out.textContent = res.status + "\n" + text;
  }

  document.getElementById("ping").addEventListener("click", async function () {
    var out = document.getElementById("ping-result");
    try {
      await show(out, await fetch("/api/public/ping"));
    } catch (err) {
      out.textContent = "error: " + err.message;
    }
  });

  var form = document.getElementById("order-form");
  form.addEventListener("submit", async function (event) {
    event.preventDefault();
    var out = document.getElementById("order-result");
    var headers = { "Content-Type": "application/json" };
    if (form.token.value) {
      headers.Authorization = "Bearer " + form.token.value;
    }
    try {
      var res = await fetch("/api/orders", {
        method: "POST",
        headers: headers,
        body: JSON.stringify({ item: form.item.value, quantity: Number(form.quantity.value) }),
      });
      await show(out, res);
    } catch (err) {
      out.textContent = "error: " + err.message;
    }
  });

  window.addEventListener("hashchange", render);
  render();
})();
