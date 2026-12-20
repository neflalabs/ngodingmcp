// login.js — menampilkan error, masking instan tanpa flash karakter, toggle visibility token, dan state submit.
(function () {
  "use strict";

  const token = document.getElementById("token");
  const toggle = document.getElementById("btnToggleToken");
  const useTextSecurity =
    typeof CSS !== "undefined" &&
    typeof CSS.supports === "function" &&
    CSS.supports("-webkit-text-security", "disc");

  let revealed = false;
  function applyMask() {
    if (!token) return;
    if (revealed) {
      token.type = "text";
      token.classList.remove("is-masked");
    } else if (useTextSecurity) {
      token.type = "text";
      token.classList.add("is-masked");
    } else {
      token.type = "password";
      token.classList.remove("is-masked");
    }
  }

  applyMask();

  if (new URLSearchParams(location.search).get("error") === "1") {
    const error = document.getElementById("error");
    if (error) error.classList.add("visible");
    if (token) {
      token.focus();
      token.select();
    }
  }

  if (toggle && token) {
    toggle.addEventListener("click", () => {
      revealed = !revealed;
      applyMask();
      const use = toggle.querySelector("use");
      if (use) use.setAttribute("href", revealed ? "#i-eyeOff" : "#i-eye");
      const label = revealed ? "Hide token" : "Show token";
      toggle.title = label;
      toggle.setAttribute("aria-label", label);
      toggle.setAttribute("aria-pressed", String(revealed));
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
