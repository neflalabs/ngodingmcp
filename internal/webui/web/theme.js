"use strict";

// Light/dark theme. Loaded in <head> so the theme applies before first paint.
// Cycles system → light → dark via [data-theme-toggle].
// In system mode no key is stored in localStorage and the page follows
// prefers-color-scheme live; light/dark save an explicit choice.
(function () {
  const KEY = "ngodingmcp-theme";
  const ORDER = ["system", "light", "dark"];
  const ICONS = { system: "monitor", light: "sun", dark: "moon" };
  const FALLBACK = { system: "◐", light: "☀", dark: "☾" };
  const LABELS = { system: "System", light: "Light", dark: "Dark" };
  const media = window.matchMedia ? window.matchMedia("(prefers-color-scheme: light)") : null;
  let memMode = null;

  function saved() {
    try {
      const v = localStorage.getItem(KEY);
      return v === "light" || v === "dark" ? v : null;
    } catch (_) {
      return memMode; // storage blocked: keep in-memory choice for this page view
    }
  }

  function mode() {
    return saved() || "system";
  }

  function resolve(m) {
    return m === "system" ? (media && media.matches ? "light" : "dark") : m;
  }

  function apply() {
    const m = mode();
    const theme = resolve(m);
    const next = ORDER[(ORDER.indexOf(m) + 1) % ORDER.length];
    document.documentElement.dataset.theme = theme;
    document.documentElement.dataset.themeMode = m;
    document.querySelectorAll("[data-theme-toggle]").forEach((btn) => {
      const icon = ICONS[m];
      if (window.NGIcon) btn.innerHTML = window.NGIcon.html(icon);
      else btn.textContent = FALLBACK[m];
      const current = m === "system" ? LABELS[m] + " (" + theme + ")" : LABELS[m];
      btn.title = "Theme: " + current + " — switch to " + next;
      btn.setAttribute("aria-label", btn.title);
    });
  }

  function toggle() {
    const next = ORDER[(ORDER.indexOf(mode()) + 1) % ORDER.length];
    try {
      if (next === "system") localStorage.removeItem(KEY);
      else localStorage.setItem(KEY, next);
      memMode = null;
    } catch (_) {
      memMode = next === "system" ? null : next;
    }
    apply();
  }

  apply();
  if (media) {
    const onChange = () => { if (!saved()) apply(); };
    if (media.addEventListener) media.addEventListener("change", onChange);
    else if (media.addListener) media.addListener(onChange);
  }
  // Another tab changed the choice.
  window.addEventListener("storage", (ev) => { if (ev.key === KEY) apply(); });

  document.addEventListener("DOMContentLoaded", () => {
    document.querySelectorAll("[data-theme-toggle]").forEach((btn) => {
      btn.addEventListener("click", toggle);
    });
    apply();
  });
})();
