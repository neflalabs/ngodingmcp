// components/checklist.js — Composable interactive checklist chip group.
// Enhances existing checkbox labels inside a container with custom SVG checks and a live count badge.

function checkSvg() {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", "icon ui-check-icon");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "M20 6 9 17l-5-5");
  svg.appendChild(path);
  return svg;
}

export function enhanceChecklistGroup(containerEl, options = {}) {
  if (!containerEl || containerEl.dataset.uiEnhanced === "checklist") return null;
  containerEl.dataset.uiEnhanced = "checklist";
  containerEl.classList.add("ui-checklist");

  const inputs = Array.from(containerEl.querySelectorAll('input[type="checkbox"]'));
  for (const input of inputs) {
    const label = input.closest("label");
    if (!label) continue;
    label.classList.add("ui-check-chip");
    input.classList.add("ui-check-input");

    const box = document.createElement("span");
    box.className = "ui-check-box";
    box.setAttribute("aria-hidden", "true");
    box.appendChild(checkSvg());
    input.insertAdjacentElement("afterend", box);

    input.addEventListener("change", sync);
  }

  let countEl = null;
  if (options.countTarget) {
    countEl = options.countTarget;
  }

  function sync() {
    let checkedCount = 0;
    for (const input of inputs) {
      const label = input.closest("label");
      const checked = !!input.checked;
      if (checked) checkedCount++;
      if (label) {
        label.classList.toggle("is-checked", checked);
        label.classList.toggle("is-disabled", !!input.disabled);
      }
    }
    if (countEl) {
      countEl.textContent = options.formatCount
        ? options.formatCount(checkedCount, inputs.length)
        : checkedCount > 0
          ? `${checkedCount} selected`
          : "None selected";
    }
  }

  sync();
  return { el: containerEl, sync };
}
