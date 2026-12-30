// components/toggle.js — Composable switch toggle enhancing a native <input type="checkbox">.
// Keeps the original checkbox in the DOM so IDs, form reads, and change listeners work unchanged.

export function enhanceToggle(inputEl, options = {}) {
  if (!inputEl || inputEl.type !== "checkbox") return null;
  if (inputEl.dataset.uiEnhanced === "toggle") return null;
  inputEl.dataset.uiEnhanced = "toggle";

  const labelEl = inputEl.closest("label");
  if (!labelEl) return null;

  labelEl.classList.add("ui-toggle");
  if (options.compact) labelEl.classList.add("is-compact");

  const track = document.createElement("span");
  track.className = "ui-toggle-track";
  track.setAttribute("aria-hidden", "true");
  const thumb = document.createElement("span");
  thumb.className = "ui-toggle-thumb";
  track.appendChild(thumb);

  inputEl.classList.add("ui-toggle-input");
  inputEl.setAttribute("role", "switch");
  inputEl.setAttribute("aria-checked", inputEl.checked ? "true" : "false");
  inputEl.insertAdjacentElement("afterend", track);

  function sync() {
    const checked = !!inputEl.checked;
    labelEl.classList.toggle("is-checked", checked);
    labelEl.classList.toggle("is-disabled", !!inputEl.disabled);
    inputEl.setAttribute("aria-checked", checked ? "true" : "false");
  }

  inputEl.addEventListener("change", sync);
  inputEl.addEventListener("ui:sync", sync);
  sync();

  return { el: labelEl, sync };
}
