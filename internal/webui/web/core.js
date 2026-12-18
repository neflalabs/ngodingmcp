// core.js — Shared DOM helpers, reactive state store, API wrapper, formatters,
// and sidebar controls used across all Web UI modules.

export const $ = (id) => document.getElementById(id);

// Ikon dari sprite global (icons.js); fallback untuk kasus aset gagal dimuat.
export function iconEl(name, className = "icon") {
  if (window.NGIcon) return window.NGIcon.el(name, className);
  const el = document.createElement("span");
  el.className = className;
  el.textContent = name === "x" ? "✕" : name === "pencil" ? "✏" : "•";
  return el;
}

export const editor = $("editor");
export const lineNumbers = $("lineNumbers");
export const treeEl = $("tree");
export const searchResults = $("searchResults");
export const syntaxBanner = $("syntaxBanner");
export const externalBanner = $("externalChangeBanner");

// Shared callback registry populated by app.js during bootstrap to avoid
// circular imports between feature modules.
export const ctx = {
  openFile: async () => {},
  loadTree: async () => {},
  scheduleTreeRefresh: () => {},
  scheduleStatsRefresh: () => {},
  loadProcesses: async () => {},
  closeProcLogs: () => {},
  getProcLogsName: () => null,
  setActiveNode: () => {},
  jumpToLine: () => {},
  updateCursor: () => {},
  updateLineNumbers: () => {},
  updateTokenEstimate: () => {},
  updateTokenEstimateNow: () => {},
  markDirty: () => {},
  getTab: () => null,
  ensureTab: () => null,
  syncCurrentTab: () => {},
  snapshotCurrentTab: () => {},
  applyTabToEditor: () => {},
  resetEditorView: () => {},
  clearTabs: () => {},
  dropTabs: () => {},
  remapTabPaths: () => {},
  renderTabs: () => {},
  showExternalConflict: () => {},
  clearExternalConflict: () => {},
  updateUI: () => {},
  remapExpandedDirs: () => {},
  pruneExpandedDirs: () => {},
  loadWorkspaces: async () => {},
  getOpenTabs: () => [],
};

/**
 * Returns a debounced wrapper around fn with cancel() and flush() helpers.
 */
export function debounce(fn, delay) {
  let timer = null;
  const debounced = (...args) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), delay);
  };
  debounced.cancel = () => clearTimeout(timer);
  debounced.flush = (...args) => {
    clearTimeout(timer);
    fn(...args);
  };
  return debounced;
}

// Reactive state store: changes to tracked keys trigger targeted UI updates.
const stateListeners = new Map();

export function onState(keys, fn) {
  for (const k of keys) {
    if (!stateListeners.has(k)) stateListeners.set(k, new Set());
    stateListeners.get(k).add(fn);
  }
}

const rawState = {
  currentPath: null,
  dirty: false,
  expandedDirs: new Set(),
  activeNode: null,
  lastLineCount: 0,
  externalConflict: false,
  sseState: "connecting", // "connecting" | "connected" | "reconnecting"
  lastSeq: 0,
  lastSelfWritePath: null,
  lastSelfWriteAt: 0,
};

export const state = new Proxy(rawState, {
  set(target, prop, value) {
    const prev = target[prop];
    target[prop] = value;
    if (prev !== value && stateListeners.has(prop)) {
      for (const fn of stateListeners.get(prop)) {
        fn(value, prev);
      }
    }
    return true;
  },
});

/**
 * Makes a value safe to interpolate into innerHTML.
 */
export function escapeHtml(s) {
  return String(s).replace(/[&<>"']/g, (c) => ({
    "&": "&amp;",
    "<": "&lt;",
    ">": "&gt;",
    '"': "&quot;",
    "'": "&#39;",
  })[c]);
}

// --- API ------------------------------------------------------------------

export async function api(path, options = {}) {
  const opts = { credentials: "same-origin", ...options };
  if (opts.body !== undefined && typeof opts.body !== "string") {
    opts.body = JSON.stringify(opts.body);
  }
  if (opts.body !== undefined) {
    opts.headers = { "Content-Type": "application/json", ...(opts.headers || {}) };
  }
  const res = await fetch("/api" + path, opts);
  if (res.status === 401) {
    location.href = "/login";
    throw new Error("unauthorized");
  }
  const data = await res.json().catch(() => ({}));
  if (!res.ok) {
    const err = new Error(data.error || res.statusText);
    err.status = res.status;
    err.data = data;
    throw err;
  }
  return data;
}

// --- Status & Formatters --------------------------------------------------

export function setStatus(msg, isError = false) {
  const el = $("status");
  el.textContent = msg;
  el.classList.toggle("error", isError);
}

export function formatBytes(n) {
  if (n >= 1048576) return (n / 1048576).toFixed(1) + " MB";
  if (n >= 1024) return (n / 1024).toFixed(1) + " KB";
  return n + " B";
}

export function formatProcDuration(ms) {
  if (!ms || ms < 1000) return (ms || 0) + "ms";
  const s = Math.round(ms / 1000);
  if (s < 60) return s + "s";
  const m = Math.floor(s / 60);
  if (m < 60) return m + "m " + (s % 60) + "s";
  return Math.floor(m / 60) + "h " + (m % 60) + "m";
}

// Cached line counter: avoids rebuilding multi-thousand-line strings on every keystroke.
export function countLinesFast(text) {
  if (!text) return 1;
  let count = 1;
  let idx = -1;
  while ((idx = text.indexOf("\n", idx + 1)) !== -1) {
    count++;
  }
  return count;
}

// --- Sidebar --------------------------------------------------------------

const SIDEBAR_KEY = "ngodingmcp.sidebarCollapsed";
const mobileMedia = window.matchMedia ? window.matchMedia("(max-width: 720px)") : null;

export function isMobileViewport() {
  return mobileMedia ? mobileMedia.matches : window.innerWidth <= 720;
}

export function setSidebarCollapsed(collapsed, remember = true) {
  $("layout").classList.toggle("sidebar-collapsed", collapsed);
  const btn = $("btnSidebar");
  btn.setAttribute("aria-expanded", String(!collapsed));
  btn.title = (collapsed ? "Show sidebar" : "Collapse sidebar") + " (Ctrl+B)";
  if (remember && !isMobileViewport()) {
    try {
      localStorage.setItem(SIDEBAR_KEY, collapsed ? "1" : "0");
    } catch (_) {
      /* storage blocked */
    }
  }
}

export function toggleSidebar() {
  setSidebarCollapsed(!$("layout").classList.contains("sidebar-collapsed"));
}

export function initSidebar() {
  let collapsed = false;
  if (isMobileViewport()) {
    collapsed = true;
  } else {
    try {
      collapsed = localStorage.getItem(SIDEBAR_KEY) === "1";
    } catch (_) {
      /* storage blocked */
    }
  }
  // Apply without the slide animation on page load.
  $("layout").style.transition = "none";
  setSidebarCollapsed(collapsed, false);
  requestAnimationFrame(() => {
    $("layout").style.transition = "";
  });
}
