// login.js — menampilkan error, toggle visibility token, dan state submit.
(function () {
  "use strict";

  if (new URLSearchParams(location.search).get("error") === "1") {
    const error = document.getElementById("error");
    if (error) error.classList.add("visible");
    const token = document.getElementById("token");
    if (token) {
      token.focus();
      token.select();
    }
  }

  const toggle = document.getElementById("btnToggleToken");
  const token = document.getElementById("token");
  if (toggle && token) {
    toggle.addEventListener("click", () => {
      const show = token.type === "password";
      token.type = show ? "text" : "password";
      const use = toggle.querySelector("use");
      if (use) use.setAttribute("href", show ? "#i-eyeOff" : "#i-eye");
      const label = show ? "Hide token" : "Show token";
      toggle.title = label;
      toggle.setAttribute("aria-label", label);
      toggle.setAttribute("aria-pressed", String(show));
      token.focus();
    });
  }

  // Form POST melakukan navigasi; tandai tombol agar tidak bisa diklik dua kali
  // selagi request berjalan.
  const form = document.getElementById("loginForm");
  const submit = document.getElementById("btnSignIn");
  if (form && submit) {
    form.addEventListener("submit", () => {
      submit.disabled = true;
      submit.classList.add("busy");
      submit.textContent = "Signing in…";
    });
  }
})();
