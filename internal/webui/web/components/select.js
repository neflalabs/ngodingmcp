// components/select.js — Composable custom combobox/listbox replacing native <select>.
// Keeps the original <select> in the DOM (visually hidden) so existing IDs, form values,
// and event listeners continue to work unchanged.

let openSelectCloser = null;

function chevronSvg() {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", "icon ui-select-caret");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "m6 9 6 6 6-6");
  svg.appendChild(path);
  return svg;
}

function checkSvg() {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", "icon ui-select-check");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "M20 6 9 17l-5-5");
  svg.appendChild(path);
  return svg;
}

export function enhanceSelect(selectEl, options = {}) {
  if (!selectEl || selectEl.dataset.uiEnhanced === "select") return null;
  selectEl.dataset.uiEnhanced = "select";

  const wrapper = document.createElement("div");
  wrapper.className = "ui-select" + (options.compact ? " is-compact" : "") + (options.className ? " " + options.className : "");

  const trigger = document.createElement("button");
  trigger.type = "button";
  trigger.className = "ui-select-trigger";
  trigger.setAttribute("aria-haspopup", "listbox");
  trigger.setAttribute("aria-expanded", "false");
  const labelText = selectEl.getAttribute("aria-label") || options.ariaLabel || "";
  if (labelText) trigger.setAttribute("aria-label", labelText);

  const labelEl = document.createElement("span");
  labelEl.className = "ui-select-label";
  trigger.appendChild(labelEl);
  trigger.appendChild(chevronSvg());

  const menu = document.createElement("div");
  menu.className = "ui-select-menu";
  menu.setAttribute("role", "listbox");
  menu.hidden = true;

  const parent = selectEl.parentNode;
  if (parent) {
    parent.insertBefore(wrapper, selectEl);
  }
  wrapper.appendChild(selectEl);
  selectEl.classList.add("ui-native-sr");
  selectEl.tabIndex = -1;
  selectEl.setAttribute("aria-hidden", "true");
  wrapper.appendChild(trigger);
  wrapper.appendChild(menu);

  let isOpen = false;
  let activeIndex = -1;

  function getItems() {
    return Array.from(selectEl.options).map((opt, idx) => ({
      index: idx,
      value: opt.value,
      label: opt.textContent,
      disabled: opt.disabled,
    }));
  }

  function renderLabel() {
    const selected = selectEl.options[selectEl.selectedIndex];
    labelEl.textContent = selected ? selected.textContent : "";
    trigger.disabled = !!selectEl.disabled;
  }

  function renderOptions() {
    menu.innerHTML = "";
    const items = getItems();
    items.forEach((item, idx) => {
      const optBtn = document.createElement("button");
      optBtn.type = "button";
      optBtn.className = "ui-select-option";
      optBtn.setAttribute("role", "option");
      const isSelected = idx === selectEl.selectedIndex;
      optBtn.setAttribute("aria-selected", isSelected ? "true" : "false");
      optBtn.classList.toggle("is-selected", isSelected);
      optBtn.classList.toggle("is-active", idx === activeIndex);
      optBtn.disabled = item.disabled;
      optBtn.dataset.value = item.value;

      const textSpan = document.createElement("span");
      textSpan.className = "ui-select-option-label";
      textSpan.textContent = item.label;
      optBtn.appendChild(textSpan);
      if (isSelected) optBtn.appendChild(checkSvg());

      optBtn.addEventListener("click", (e) => {
        e.stopPropagation();
        if (item.disabled) return;
        selectIndex(idx);
        close();
        trigger.focus();
      });
      menu.appendChild(optBtn);
    });
  }

  function positionMenu() {
    const rect = trigger.getBoundingClientRect();
    const vh = window.innerHeight || document.documentElement.clientHeight || 800;
    const spaceBelow = vh - rect.bottom - 12;
    const spaceAbove = rect.top - 12;
    const flipUp = spaceBelow < 180 && spaceAbove > spaceBelow;
    wrapper.classList.toggle("is-up", flipUp);
    const maxH = Math.max(120, Math.min(260, flipUp ? spaceAbove : spaceBelow));
    menu.style.maxHeight = `${Math.round(maxH)}px`;
  }

  function selectIndex(idx) {
    if (idx < 0 || idx >= selectEl.options.length) return;
    if (selectEl.selectedIndex !== idx) {
      selectEl.selectedIndex = idx;
      selectEl.dispatchEvent(new Event("change", { bubbles: true }));
    }
    renderLabel();
  }

  function updateActiveOption(idx) {
    const buttons = Array.from(menu.querySelectorAll(".ui-select-option"));
    if (buttons.length === 0) return;
    activeIndex = Math.max(0, Math.min(buttons.length - 1, idx));
    buttons.forEach((btn, i) => {
      btn.classList.toggle("is-active", i === activeIndex);
    });
    const activeBtn = buttons[activeIndex];
    if (activeBtn && typeof activeBtn.scrollIntoView === "function") {
      activeBtn.scrollIntoView({ block: "nearest" });
    }
  }

  function open() {
    if (isOpen || selectEl.disabled) return;
    if (openSelectCloser && openSelectCloser !== close) openSelectCloser();
    isOpen = true;
    openSelectCloser = close;
    activeIndex = selectEl.selectedIndex >= 0 ? selectEl.selectedIndex : 0;
    renderOptions();
    menu.hidden = false;
    positionMenu();
    wrapper.classList.add("is-open");
    trigger.setAttribute("aria-expanded", "true");
    document.addEventListener("click", onOutsideClick, true);
    window.addEventListener("resize", positionMenu);
  }

  function close() {
    if (!isOpen) return;
    isOpen = false;
    if (openSelectCloser === close) openSelectCloser = null;
    menu.hidden = true;
    wrapper.classList.remove("is-open", "is-up");
    trigger.setAttribute("aria-expanded", "false");
    document.removeEventListener("click", onOutsideClick, true);
    window.removeEventListener("resize", positionMenu);
  }

  function onOutsideClick(e) {
    if (!wrapper.contains(e.target)) close();
  }

  trigger.addEventListener("click", (e) => {
    e.stopPropagation();
    if (isOpen) close();
    else open();
  });

  trigger.addEventListener("keydown", (e) => {
    const len = selectEl.options.length;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      if (!isOpen) open();
      else updateActiveOption(activeIndex + 1);
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      if (!isOpen) open();
      else updateActiveOption(activeIndex - 1);
    } else if (e.key === "Home") {
      e.preventDefault();
      if (isOpen) updateActiveOption(0);
    } else if (e.key === "End") {
      e.preventDefault();
      if (isOpen) updateActiveOption(len - 1);
    } else if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      if (!isOpen) open();
      else if (activeIndex >= 0 && !selectEl.options[activeIndex]?.disabled) {
        selectIndex(activeIndex);
        close();
      }
    } else if (e.key === "Escape" && isOpen) {
      e.preventDefault();
      e.stopPropagation();
      close();
    }
  });

  selectEl.addEventListener("change", () => {
    renderLabel();
    if (isOpen) renderOptions();
  });
  selectEl.addEventListener("ui:sync", () => {
    renderLabel();
    if (isOpen) renderOptions();
  });

  renderLabel();

  return {
    el: wrapper,
    sync: () => {
      renderLabel();
      if (isOpen) renderOptions();
    },
    close,
  };
}
