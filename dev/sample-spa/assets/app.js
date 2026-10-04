// goserve demo SPA: tiny hash router + quota widget + email form.
(function () {
  "use strict";

  var routes = {
    home: { title: "Home", text: "This page is served by goserve. Change the hash to trigger client-side routing." },
    about: { title: "About", text: "The SPA is served from a pluggable backend (local dir, S3, GCS or a proxy FQDN)." },
    contact: { title: "Contact", text: "Email sending is rate limited per client via a cookie-based usage bucket." },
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

  async function refreshQuota() {
    try {
      var res = await fetch("/api/v1/usage");
      document.getElementById("quota").textContent = JSON.stringify(await res.json(), null, 2);
    } catch (err) {
      document.getElementById("quota").textContent = "quota unavailable: " + err.message;
    }
  }

  var form = document.getElementById("mail-form");
  form.addEventListener("submit", async function (event) {
    event.preventDefault();
    var out = document.getElementById("result");
    out.textContent = "sending…";
    try {
      var res = await fetch("/api/v1/email", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          to: [form.to.value],
          subject: form.subject.value,
          text: form.body.value,
        }),
      });
      out.textContent = res.status + " " + JSON.stringify(await res.json());
      refreshQuota();
    } catch (err) {
      out.textContent = "error: " + err.message;
    }
  });

  window.addEventListener("hashchange", function () {
    render();
    refreshQuota();
  });

  render();
  refreshQuota();
})();