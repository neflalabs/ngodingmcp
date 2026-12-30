// shortcuts.js — Centralized keyboard shortcut registry, chord engine,
// mouse-free navigation across all Web UI menus/modals, and helper popup.

import { $, editor, state, isMobileViewport, setSidebarCollapsed, toggleSidebar, setStatus, ctx } from "./core.js";

const CHORD_TIMEOUT_MS = 800;
const KEYMAP_STORAGE_KEY = "ngodingmcp_keymap_mode";
const IS_MAC = typeof navigator !== "undefined" && /Mac|iPhone|iPad|iPod/i.test(navigator.platform || navigator.userAgent || "");

function detectStandalonePWA() {
  if (typeof window === "undefined") return false;
  try {
    if (window.matchMedia && window.matchMedia("(display-mode: standalone)").matches) return true;
  } catch {
    // ignore matchMedia errors
  }
  return Boolean(window.navigator && window.navigator.standalone === true);
}

function getKeymapPreference() {
  try {
    const v = localStorage.getItem(KEYMAP_STORAGE_KEY);
    if (v === "pwa" || v === "browser" || v === "auto") return v;
  } catch {
    // ignore storage errors
  }
  return "auto";
}

function setKeymapPreference(mode) {
  const safe = mode === "pwa" || mode === "browser" ? mode : "auto";
  try {
    localStorage.setItem(KEYMAP_STORAGE_KEY, safe);
  } catch {
    // ignore storage errors
  }
  syncKeymapBadge();
  return safe;
}

function isCommonKeymapActive() {
  const pref = getKeymapPreference();
  if (pref === "pwa") return true;
  if (pref === "browser") return false;
  return detectStandalonePWA();
}

function syncKeymapBadge() {
  const badge = $("shortcutsModeBadge");
  const select = $("shortcutsModeSelect");
  const pwa = isCommonKeymapActive();
  if (badge) {
    badge.textContent = pwa ? "PWA Mode" : "Browser Mode";
    badge.classList.toggle("is-pwa", pwa);
    badge.title = pwa
      ? "Desktop / VS Code-style common shortcuts active"
      : "Browser-safe shortcuts active (switch to PWA / Common for Ctrl+P, Ctrl+Shift+P, etc.)";
  }
  if (select && select.value !== getKeymapPreference()) {
    select.value = getKeymapPreference();
  }
}

// Declarative list rendered inside #shortcutsModal so documentation stays in sync.
function getShortcutSections() {
  const pwa = isCommonKeymapActive();
  return [
    {
      id: "global",
      title: "Global",
      items: [
        { keys: pwa ? ["Ctrl+Shift+P", "?"] : ["?", "Ctrl+/"], desc: "Shortcuts help", keywords: "help cheatsheet guide command" },
        { keys: ["Esc"], desc: "Close top modal / overlay", keywords: "cancel dismiss" },
        { keys: ["Ctrl+B"], desc: "Toggle sidebar", keywords: "panel collapse hide" },
        { keys: pwa ? ["Ctrl+P", "/"] : ["Ctrl+K", "/"], desc: "Content search", keywords: "find grep quick open" },
        { keys: ["Ctrl+Shift+F"], desc: "Global Search & Replace", keywords: "find replace modal" },
        { keys: ["Alt+T"], desc: "Toggle theme", keywords: "dark light appearance" },
        { keys: ["Alt+U"], desc: "Upload files", keywords: "import modal" },
        { keys: ["Alt+Shift+Y"], desc: "Disable YOLO mode", keywords: "stop emergency" },
        { keys: ["Alt+Shift+R"], desc: "Restart server (confirm)", keywords: "reboot reload service" },
      ],
    },
    {
      id: "navigation",
      title: pwa ? "Navigation · Common & g" : "Navigation · g chords",
      items: [
        { keys: pwa ? ["Ctrl+Shift+G", "g h"] : ["g h", "Alt+H"], desc: "History & Logs", keywords: "activity changes git logs" },
        { keys: ["g c"], desc: "History → Changes", keywords: "working staged diff" },
        { keys: ["g g"], desc: "History → Git History", keywords: "commits log" },
        { keys: ["g l"], desc: "History → System Logs", keywords: "sse stream" },
        { keys: pwa ? ["Ctrl+Shift+O", "g w"] : ["g w", "Alt+W"], desc: "Switch workspace", keywords: "switch project" },
        { keys: pwa ? ["Ctrl+,", "g s"] : ["g s", "Alt+,"], desc: "Settings modal", keywords: "config preferences" },
        { keys: ["g e"], desc: "Focus Editor", keywords: "code text" },
        { keys: ["g f"], desc: "Focus File Tree", keywords: "explorer sidebar" },
        { keys: ["g p"], desc: "Focus Processes", keywords: "background tasks" },
      ],
    },
    {
      id: "editor",
      title: "Editor & Tabs",
      items: [
        { keys: ["Ctrl+S"], desc: "Save active file", keywords: "write disk" },
        { keys: pwa ? ["Alt+← / →", "Ctrl+PgUp / Dn"] : ["Alt+[", "Alt+]"], desc: "Previous / next tab", keywords: "switch cycle" },
        { keys: ["Alt+X"], desc: "Close active tab", keywords: "dismiss" },
        { keys: pwa ? ["Ctrl+Alt+N"] : ["Alt+N"], desc: "New file", keywords: "create" },
        { keys: ["Alt+Shift+N"], desc: "New folder", keywords: "mkdir directory create" },
        { keys: ["Alt+E", "Alt+P"], desc: "Markdown Edit / Preview", keywords: "toggle render" },
        { keys: ["Alt+R"], desc: "Rename active file", keywords: "move" },
        { keys: ["Alt+Delete"], desc: "Delete active file", keywords: "remove confirm" },
        { keys: ["Alt+L"], desc: "Reload on disk conflict", keywords: "sync external" },
      ],
    },
    {
      id: "history",
      title: "History & Logs",
      items: [
        { keys: ["1 / 2 / 3"], desc: "Changes / Git / Logs tab", keywords: "lens switch" },
        { keys: ["/"], desc: "Focus search / filter", keywords: "find" },
        { keys: ["j / k"], desc: "Next / previous commit or file", keywords: "navigate up down" },
        { keys: ["o", "Enter"], desc: "Open selected file", keywords: "editor" },
        { keys: ["u"], desc: "Unified / Split diff", keywords: "view toggle" },
        { keys: ["c"], desc: "Copy diff or path", keywords: "clipboard" },
        { keys: ["p"], desc: "Pause / resume SSE logs", keywords: "freeze stream" },
        { keys: ["r"], desc: "Refresh list & status", keywords: "reload" },
      ],
    },
    {
      id: "tree",
      title: "File Tree & Search",
      items: [
        { keys: ["↓ / j", "↑ / k"], desc: "Move focus down / up", keywords: "navigate list" },
        { keys: ["→", "←"], desc: "Expand / collapse folder", keywords: "directory" },
        { keys: ["Enter"], desc: "Open file / toggle folder", keywords: "select" },
        { keys: ["F2"], desc: "Rename focused item", keywords: "edit name" },
        { keys: ["Delete"], desc: "Delete focused item", keywords: "remove" },
      ],
    },
    {
      id: "modals",
      title: "Other Modals",
      items: [
        { keys: ["1 – 4"], desc: "Switch Workspaces / Settings tabs", keywords: "section" },
        { keys: ["/", "r"], desc: "Filter / refresh Workspaces", keywords: "search reload" },
        { keys: ["Alt+D"], desc: "Dry Run (Search & Replace)", keywords: "simulate preview" },
        { keys: ["Ctrl+Enter"], desc: "Execute Replace (confirm)", keywords: "apply" },
        { keys: ["r / c / s"], desc: "Restart / Clear / Stop (Process Logs)", keywords: "kill terminate" },
      ],
    },
  ];
}

let chordPending = false;
let chordTimer = null;

function formatKeyToken(label) {
  return IS_MAC ? label.replace(/Ctrl\+/g, "⌘").replace(/Alt\+/g, "⌥").replace(/Shift\+/g, "⇧") : label;
}

function isEditableTarget(el) {
  if (!el || el === document.body) return false;
  const tag = (el.tagName || "").toUpperCase();
  if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT") return true;
  return Boolean(el.isContentEditable);
}

function isDialogOpen(id) {
  const el = $(id);
  return Boolean(el && el.open);
}

function openModalButton(btnId, { focus = false } = {}) {
  const btn = $(btnId);
  if (btn && !btn.disabled && !btn.classList.contains("hidden")) {
    btn.click();
    if (focus) btn.focus({ preventScroll: true });
    return true;
  }
  return false;
}

function ensureSidebarOpen() {
  const layout = $("layout");
  if (layout && layout.classList.contains("sidebar-collapsed")) {
    setSidebarCollapsed(false, false);
  }
}

let chordStatusActive = false;

function clearChord() {
  chordPending = false;
  if (chordTimer) {
    clearTimeout(chordTimer);
    chordTimer = null;
  }
  if (chordStatusActive) {
    chordStatusActive = false;
    const statusEl = $("status");
    if (statusEl && statusEl.textContent === "shortcut: g …") {
      setStatus("ready");
    }
  }
}

function armChord() {
  clearChord();
  chordPending = true;
  chordStatusActive = true;
  setStatus("shortcut: g …");
  chordTimer = setTimeout(clearChord, CHORD_TIMEOUT_MS);
}

function renderShortcutsModal(filter = "") {
  const body = $("shortcutsModalBody");
  if (!body) return;
  const q = filter.trim().toLowerCase();
  body.textContent = "";

  let renderedCount = 0;
  for (const section of getShortcutSections()) {
    const items = section.items.filter((item) => {
      if (!q) return true;
      const hay = `${section.title} ${item.keys.join(" ")} ${item.desc} ${item.keywords || ""}`.toLowerCase();
      return hay.includes(q);
    });
    if (!items.length) continue;
    renderedCount += items.length;

    const card = document.createElement("section");
    card.className = "shortcuts-section";
    const h = document.createElement("h4");
    h.className = "shortcuts-section-title";
    h.textContent = section.title;
    card.appendChild(h);

    const list = document.createElement("div");
    list.className = "shortcuts-list";
    for (const item of items) {
      const row = document.createElement("div");
      row.className = "shortcuts-row";

      const desc = document.createElement("span");
      desc.className = "shortcuts-desc";
      desc.textContent = item.desc;

      const keys = document.createElement("span");
      keys.className = "shortcuts-keys";
      item.keys.forEach((k, idx) => {
        if (idx > 0) {
          const sep = document.createElement("span");
          sep.className = "shortcuts-or";
          sep.textContent = "/";
          keys.appendChild(sep);
        }
        const kbd = document.createElement("kbd");
        kbd.className = "kbd-chip";
        kbd.textContent = formatKeyToken(k);
        keys.appendChild(kbd);
      });

      row.append(desc, keys);
      list.appendChild(row);
    }
    card.appendChild(list);
    body.appendChild(card);
  }

  if (renderedCount === 0) {
    const empty = document.createElement("div");
    empty.className = "shortcuts-empty";
    empty.textContent = `No shortcuts match "${filter}".`;
    body.appendChild(empty);
  }
}

export function openShortcutsHelp() {
  const modal = $("shortcutsModal");
  if (!modal) return;
  syncKeymapBadge();
  const input = $("shortcutsFilter");
  if (input) input.value = "";
  renderShortcutsModal("");
  if (!modal.open) modal.showModal();
  if (input) setTimeout(() => input.focus(), 0);
}

export function toggleShortcutsHelp() {
  const modal = $("shortcutsModal");
  if (!modal) return;
  if (modal.open) modal.close();
  else openShortcutsHelp();
}

function getTreeRows() {
  const tree = $("tree");
  if (!tree || tree.classList.contains("hidden")) return [];
  return Array.from(tree.querySelectorAll(".node")).filter((el) => !el.closest(".hidden"));
}

function getSearchResultRows() {
  const box = $("searchResults");
  if (!box || box.classList.contains("hidden")) return [];
  return Array.from(box.querySelectorAll(".hit")).filter((el) => !el.closest(".hidden"));
}

function focusRelativeRow(rows, currentEl, delta) {
  if (!rows.length) return false;
  const idx = rows.indexOf(currentEl);
  const nextIdx = idx === -1 ? (delta > 0 ? 0 : rows.length - 1) : Math.max(0, Math.min(rows.length - 1, idx + delta));
  const target = rows[nextIdx];
  if (!target) return false;
  if (!target.hasAttribute("tabindex")) target.tabIndex = -1;
  target.focus();
  target.scrollIntoView({ block: "nearest" });
  return true;
}

function handleTreeKey(ev) {
  const tree = $("tree");
  if (!tree || !tree.contains(ev.target)) return false;
  if (ev.target.closest("button, a, input, textarea, select")) return false;
  const rows = getTreeRows();
  if (!rows.length) return false;
  const cur = ev.target.closest(".node") || rows[0];

  if (ev.key === "ArrowDown" || (!ev.ctrlKey && !ev.metaKey && !ev.altKey && ev.key === "j")) {
    ev.preventDefault();
    return focusRelativeRow(rows, cur, 1);
  }
  if (ev.key === "ArrowUp" || (!ev.ctrlKey && !ev.metaKey && !ev.altKey && ev.key === "k")) {
    ev.preventDefault();
    return focusRelativeRow(rows, cur, -1);
  }
  if (ev.key === "Enter" || ev.key === " ") {
    ev.preventDefault();
    cur.click();
    return true;
  }
  if (ev.key === "ArrowRight") {
    const isDir = cur.dataset.type === "dir" || cur.classList.contains("dir");
    if (isDir) {
      ev.preventDefault();
      if (!cur.classList.contains("open")) {
        cur.click();
      } else {
        focusRelativeRow(rows, cur, 1);
      }
      return true;
    }
  }
  if (ev.key === "ArrowLeft") {
    const isDir = cur.dataset.type === "dir" || cur.classList.contains("dir");
    if (isDir && cur.classList.contains("open")) {
      ev.preventDefault();
      cur.click();
      return true;
    }
  }
  if (ev.key === "F2") {
    ev.preventDefault();
    cur.click();
    return openModalButton("btnRename");
  }
  if (ev.key === "Delete") {
    ev.preventDefault();
    cur.click();
    return openModalButton("btnDelete");
  }
  return false;
}

function handleSearchResultsKey(ev) {
  const box = $("searchResults");
  if (!box || box.classList.contains("hidden")) return false;
  if (!box.contains(ev.target) && ev.target !== $("searchInput")) return false;
  const rows = getSearchResultRows();
  if (!rows.length) return false;

  if (ev.key === "ArrowDown") {
    ev.preventDefault();
    return focusRelativeRow(rows, ev.target, 1);
  }
  if (ev.key === "ArrowUp") {
    if (ev.target === $("searchInput")) return false;
    ev.preventDefault();
    const idx = rows.indexOf(ev.target);
    if (idx <= 0) {
      $("searchInput").focus();
      return true;
    }
    return focusRelativeRow(rows, ev.target, -1);
  }
  if ((ev.key === "Enter" || ev.key === " ") && box.contains(ev.target)) {
    ev.preventDefault();
    ev.target.click();
    return true;
  }
  return false;
}

function openWorkspaceSwitcher() {
  const layout = $("layout");
  if (layout && layout.classList.contains("sidebar-collapsed")) {
    const toggle = $("btnSidebar");
    if (toggle) toggle.click();
  }
  if (ctx.openWorkspaceDropdown) {
    requestAnimationFrame(() => ctx.openWorkspaceDropdown());
    return true;
  }
  return openModalButton("btnWorkspaces");
}

function handleWorkspacesModalKey(ev) {
  if (!(ctx.isWorkspaceSettingsOpen && ctx.isWorkspaceSettingsOpen())) return false;
  const inInput = isEditableTarget(ev.target);
  const hasMod = ev.ctrlKey || ev.metaKey || ev.altKey;

  if (!inInput && !hasMod) {
    const tabMap = { "1": "wsTabList", "2": "wsTabForm", "3": "wsTabRoots", "4": "wsTabStats" };
    if (tabMap[ev.key]) {
      ev.preventDefault();
      return openModalButton(tabMap[ev.key], { focus: true });
    }
    if ((ev.key === "ArrowRight" || ev.key === "ArrowLeft") && ev.target && ev.target.classList && ev.target.classList.contains("ws-tab")) {
      const ids = ["wsTabList", "wsTabForm", "wsTabRoots", "wsTabStats"];
      const idx = ids.indexOf(ev.target.id);
      if (idx !== -1) {
        ev.preventDefault();
        const nextIdx = (idx + (ev.key === "ArrowRight" ? 1 : -1) + ids.length) % ids.length;
        return openModalButton(ids[nextIdx], { focus: true });
      }
    }
    if (ev.key === "/") {
      ev.preventDefault();
      const f = $("wsFilter");
      if (f) f.focus();
      return true;
    }
    if (ev.key === "r") {
      ev.preventDefault();
      if ($("wsTabStats") && $("wsTabStats").classList.contains("active")) {
        return openModalButton("btnStatsRefresh");
      }
      if (ctx.refreshWorkspaces) {
        ctx.refreshWorkspaces().catch(() => {});
        return true;
      }
      return false;
    }
    if (ev.key === "j" || ev.key === "k" || ev.key === "ArrowDown" || ev.key === "ArrowUp") {
      const list = $("wsList");
      if (!list) return false;
      const rows = Array.from(list.querySelectorAll(".ws-item, button, li")).filter((el) => el.offsetParent !== null);
      if (rows.length) {
        ev.preventDefault();
        return focusRelativeRow(rows, document.activeElement, ev.key === "j" || ev.key === "ArrowDown" ? 1 : -1);
      }
    }
  }
  return false;
}

function handleSettingsModalKey(ev) {
  if (!isDialogOpen("settingsModal")) return false;
  const inInput = isEditableTarget(ev.target);
  const hasMod = ev.ctrlKey || ev.metaKey || ev.altKey;

  if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === "s") {
    const saveBtn = document.querySelector("#settingsModal button[type='submit'], #settingsModal #btnSaveSettings");
    if (saveBtn && !saveBtn.disabled) {
      ev.preventDefault();
      saveBtn.click();
      return true;
    }
  }
  if (!inInput && !hasMod) {
    const visibleTabs = Array.from(document.querySelectorAll("#settingsModal .settings-tab")).filter(
      (el) => !el.classList.contains("hidden"),
    );
    const activeTabIdx = visibleTabs.indexOf(document.activeElement);
    if (visibleTabs.length && activeTabIdx !== -1) {
      let nextIdx = -1;
      if (ev.key === "ArrowDown" || ev.key === "ArrowRight") {
        nextIdx = (activeTabIdx + 1) % visibleTabs.length;
      } else if (ev.key === "ArrowUp" || ev.key === "ArrowLeft") {
        nextIdx = (activeTabIdx - 1 + visibleTabs.length) % visibleTabs.length;
      } else if (ev.key === "Home") {
        nextIdx = 0;
      } else if (ev.key === "End") {
        nextIdx = visibleTabs.length - 1;
      }
      if (nextIdx !== -1) {
        ev.preventDefault();
        visibleTabs[nextIdx].click();
        visibleTabs[nextIdx].focus({ preventScroll: true });
        return true;
      }
    }
    const idx = parseInt(ev.key, 10) - 1;
    if (idx >= 0 && idx < 9 && visibleTabs[idx]) {
      ev.preventDefault();
      visibleTabs[idx].click();
      visibleTabs[idx].focus({ preventScroll: true });
      return true;
    }
  }
  return false;
}

function handleProcLogsModalKey(ev) {
  if (!isDialogOpen("procLogsModal")) return false;
  if (isEditableTarget(ev.target) || ev.ctrlKey || ev.metaKey || ev.altKey) return false;
  if (ev.key === "r") { ev.preventDefault(); return openModalButton("btnProcLogsRestart"); }
  if (ev.key === "c") { ev.preventDefault(); return openModalButton("btnProcLogsClear"); }
  if (ev.key === "s") { ev.preventDefault(); return openModalButton("btnProcLogsStop"); }
  return false;
}

function handleSearchReplaceModalKey(ev) {
  if (!isDialogOpen("searchReplaceModal")) return false;
  if (ev.altKey && !ev.ctrlKey && !ev.metaKey && ev.code === "KeyD") {
    ev.preventDefault();
    return openModalButton("btnSrDryRun");
  }
  if ((ev.ctrlKey || ev.metaKey) && ev.key === "Enter") {
    ev.preventDefault();
    return openModalButton("btnSrExecute");
  }
  return false;
}

export function bindShortcuts({ openTabs = [], openFile, closeTab } = {}) {
  const modal = $("shortcutsModal");
  const closeBtn = $("btnCloseShortcuts");
  const filterInput = $("shortcutsFilter");
  if (closeBtn && modal) {
    closeBtn.addEventListener("click", () => modal.close());
  }
  if (modal) {
    modal.addEventListener("click", (ev) => {
      if (ev.target === modal) modal.close();
    });
  }
  if (filterInput) {
    filterInput.addEventListener("input", () => renderShortcutsModal(filterInput.value));
  }
  const modeSelect = $("shortcutsModeSelect");
  if (modeSelect) {
    modeSelect.value = getKeymapPreference();
    modeSelect.addEventListener("change", () => {
      setKeymapPreference(modeSelect.value);
      renderShortcutsModal(filterInput ? filterInput.value : "");
      setStatus(`shortcuts profile: ${isCommonKeymapActive() ? "PWA / Common" : "Browser-safe"}`);
    });
  }
  syncKeymapBadge();

  function cycleTab(delta) {
    if (!openTabs || openTabs.length < 2 || !openFile) return;
    const idx = openTabs.findIndex((t) => t.path === state.currentPath);
    const nextIdx = (idx + delta + openTabs.length) % openTabs.length;
    const target = openTabs[nextIdx];
    if (target) openFile(target.path);
  }

  function openHubLens(lens) {
    if (openModalButton("btnActivityHistory")) {
      const tabMap = { changes: "hubTabChanges", git: "hubTabGit", logs: "hubTabLogs" };
      const id = tabMap[lens];
      if (id) openModalButton(id);
    }
  }

  document.addEventListener("keydown", (ev) => {
    // Never interfere with IME composition
    if (ev.isComposing) return;

    // Freeze global shortcuts while a confirm/alert/prompt or YOLO re-auth dialog is open
    if (isDialogOpen("uiDialog") || isDialogOpen("yoloModal")) {
      clearChord();
      return;
    }

    const ctrlOrMeta = ev.ctrlKey || ev.metaKey;
    const inEditable = isEditableTarget(ev.target);

    // Helper toggle: Ctrl/Cmd+/ works everywhere, Ctrl/Cmd+Shift+P in PWA/Common mode, `?` outside inputs
    if (ctrlOrMeta && !ev.shiftKey && !ev.altKey && ev.key === "/") {
      ev.preventDefault();
      clearChord();
      toggleShortcutsHelp();
      return;
    }
    if (isCommonKeymapActive() && ctrlOrMeta && ev.shiftKey && !ev.altKey && ev.key.toLowerCase() === "p") {
      ev.preventDefault();
      clearChord();
      toggleShortcutsHelp();
      return;
    }
    if (!ctrlOrMeta && !ev.altKey && !inEditable && ev.key === "?") {
      ev.preventDefault();
      clearChord();
      toggleShortcutsHelp();
      return;
    }

    // If shortcuts helper is open, only allow Escape (native dialog close) and filter typing
    if (isDialogOpen("shortcutsModal")) {
      clearChord();
      return;
    }

    // Escape closes top non-dialog overlay (search results, mobile sidebar)
    if (ev.key === "Escape") {
      clearChord();
      const anyModalOpen = Boolean(document.querySelector("dialog[open]"));
      if (anyModalOpen) return;
      const sr = $("searchResults");
      if (sr && !sr.classList.contains("hidden")) {
        sr.classList.add("hidden");
        return;
      }
      if (isMobileViewport() && !$("layout").classList.contains("sidebar-collapsed")) {
        setSidebarCollapsed(true, false);
        return;
      }
    }

    // Modal-specific shortcuts
    if (handleWorkspacesModalKey(ev)) return;
    if (handleSettingsModalKey(ev)) return;
    if (handleProcLogsModalKey(ev)) return;
    if (handleSearchReplaceModalKey(ev)) return;

    // While History & Logs modal is open, let changes.js handle its own shortcuts
    if (isDialogOpen("activityHistoryModal")) {
      clearChord();
      return;
    }

    // Global Ctrl/Cmd combos
    if (ctrlOrMeta && !ev.altKey) {
      const k = ev.key.toLowerCase();
      if (!ev.shiftKey && k === "b") {
        ev.preventDefault();
        toggleSidebar();
        return;
      }
      if (!ev.shiftKey && k === "k") {
        ev.preventDefault();
        ensureSidebarOpen();
        const s = $("searchInput");
        if (s) s.focus();
        return;
      }
      if (ev.shiftKey && k === "f") {
        ev.preventDefault();
        openModalButton("btnSearchReplaceModal");
        return;
      }
      // Common / PWA desktop-style bindings
      if (isCommonKeymapActive()) {
        if (!ev.shiftKey && k === "p") {
          ev.preventDefault();
          ensureSidebarOpen();
          const s = $("searchInput");
          if (s) s.focus();
          return;
        }
        if (!ev.shiftKey && ev.key === ",") {
          ev.preventDefault();
          openModalButton("btnSettings");
          return;
        }
        if (ev.shiftKey && k === "g") {
          ev.preventDefault();
          openModalButton("btnActivityHistory");
          return;
        }
        if (ev.shiftKey && k === "o") {
          ev.preventDefault();
          openWorkspaceSwitcher();
          return;
        }
        if (!ev.shiftKey && ev.key === "PageUp") {
          ev.preventDefault();
          cycleTab(-1);
          return;
        }
        if (!ev.shiftKey && ev.key === "PageDown") {
          ev.preventDefault();
          cycleTab(1);
          return;
        }
      }
    }
    if (isCommonKeymapActive() && ctrlOrMeta && ev.altKey && !ev.shiftKey && ev.code === "KeyN") {
      ev.preventDefault();
      openModalButton("btnNewFile");
      return;
    }

    // Global Alt+* combos (use ev.code for macOS consistency)
    if (ev.altKey && !ctrlOrMeta) {
      if (!ev.shiftKey) {
        switch (ev.code) {
          case "ArrowLeft": if (isCommonKeymapActive()) { ev.preventDefault(); cycleTab(-1); return; } break;
          case "ArrowRight": if (isCommonKeymapActive()) { ev.preventDefault(); cycleTab(1); return; } break;
          case "KeyT": ev.preventDefault(); openModalButton("btnTheme"); return;
          case "KeyH": ev.preventDefault(); openModalButton("btnActivityHistory"); return;
          case "KeyW": ev.preventDefault(); openWorkspaceSwitcher(); return;
          case "Comma": ev.preventDefault(); openModalButton("btnSettings"); return;
          case "KeyU": ev.preventDefault(); openModalButton("btnUpload"); return;
          case "KeyN": ev.preventDefault(); openModalButton("btnNewFile"); return;
          case "KeyR": ev.preventDefault(); openModalButton("btnRename"); return;
          case "KeyL": ev.preventDefault(); openModalButton("btnExternalReload"); return;
          case "KeyE": ev.preventDefault(); openModalButton("btnMdEdit"); return;
          case "KeyP": ev.preventDefault(); openModalButton("btnMdPreview"); return;
          case "BracketLeft": ev.preventDefault(); cycleTab(-1); return;
          case "BracketRight": ev.preventDefault(); cycleTab(1); return;
          case "KeyX":
            ev.preventDefault();
            if (state.currentPath && closeTab) closeTab(state.currentPath);
            return;
          case "Delete":
            ev.preventDefault();
            openModalButton("btnDelete");
            return;
        }
      } else {
        switch (ev.code) {
          case "KeyN": ev.preventDefault(); openModalButton("btnNewFolder"); return;
          case "KeyR": ev.preventDefault(); openModalButton("btnRestartServer"); return;
          case "KeyY": ev.preventDefault(); openModalButton("btnYoloDisableHeader"); return;
        }
      }
    }

    // Search results and file tree navigation
    if (handleSearchResultsKey(ev)) return;
    if (handleTreeKey(ev)) return;

    // Ignore single-key / chord shortcuts while typing or holding modifiers
    if (inEditable || ctrlOrMeta || ev.altKey) {
      clearChord();
      return;
    }

    // Skip single-key/chord triggers when another modal is open
    if (document.querySelector("dialog[open]")) {
      clearChord();
      return;
    }

    // `g` chord second key
    if (chordPending) {
      clearChord();
      const k = ev.key.toLowerCase();
      switch (k) {
        case "h": ev.preventDefault(); openModalButton("btnActivityHistory"); return;
        case "c": ev.preventDefault(); openHubLens("changes"); return;
        case "g": ev.preventDefault(); openHubLens("git"); return;
        case "l": ev.preventDefault(); openHubLens("logs"); return;
        case "w": ev.preventDefault(); openWorkspaceSwitcher(); return;
        case "s": ev.preventDefault(); openModalButton("btnSettings"); return;
        case "e": ev.preventDefault(); if (editor) editor.focus(); return;
        case "f": {
          ev.preventDefault();
          ensureSidebarOpen();
          const rows = getTreeRows();
          if (rows[0]) {
            if (!rows[0].hasAttribute("tabindex")) rows[0].tabIndex = -1;
            rows[0].focus();
          }
          return;
        }
        case "p": {
          ev.preventDefault();
          const proc = document.querySelector("#procList .proc-item");
          if (proc) proc.focus();
          return;
        }
      }
      return;
    }

    if (ev.key === "g") {
      armChord();
      return;
    }
    if (ev.key === "/") {
      ev.preventDefault();
      ensureSidebarOpen();
      const s = $("searchInput");
      if (s) s.focus();
      return;
    }
    if (ev.key === "R" && ev.shiftKey) {
      const btn = $("btnRefreshProc");
      if (btn && btn.offsetParent !== null) {
        ev.preventDefault();
        btn.click();
      }
    }
  });
}
