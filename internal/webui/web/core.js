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
export const externalBanner = $("externalChangeBanner");

// Shared callback registry populated by app.js during bootstrap to avoid
// circular imports between feature modules.
export const ctx = {
  openFile: async () => {},
  loadTree: async () => {},
  scheduleTreeRefresh: () => {},
  scheduleStatsRefresh: () => {},
  loadStats: async () => {},
  isStatsTabOpen: () => false,
  loadProcesses: async () => {},
  closeProcLogs: () => {},
  getProcLogsName: () => null,
  setActiveNode: () => {},
  jumpToLine: () => {},
  updateCursor: () => {},
  updateLineNumbers: () => {},
  updateLineNumbersDebounced: () => {},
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
  refreshWorkspaces: async () => {},
  connectWorkspaceEvents: () => {},
  resetChanges: () => {},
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

// --- Active Workspace (per-tab) -------------------------------------------

const ACTIVE_WS_KEY = "ngodingmcp.activeWorkspace";

export function getActiveWorkspace() {
  try {
    const fromUrl = new URLSearchParams(location.search).get("ws");
    if (fromUrl && fromUrl.trim()) return fromUrl.trim();
  } catch (_) {
    /* ignore */
  }
  try {
    return (sessionStorage.getItem(ACTIVE_WS_KEY) || "").trim();
  } catch (_) {
    return "";
  }
}

export function setActiveWorkspace(name) {
  const clean = (name || "").trim();
  try {
    if (clean) {
      sessionStorage.setItem(ACTIVE_WS_KEY, clean);
    } else {
      sessionStorage.removeItem(ACTIVE_WS_KEY);
    }
  } catch (_) {
    /* storage blocked */
  }
  try {
    const url = new URL(location.href);
    if (clean) {
      url.searchParams.set("ws", clean);
    } else {
      url.searchParams.delete("ws");
    }
    history.replaceState(null, "", url.pathname + url.search + url.hash);
  } catch (_) {
    /* history blocked */
  }
}

// --- API ------------------------------------------------------------------

export async function copyToClipboard(text, targetEl = null) {
  const value = String(text ?? "");
  if (navigator.clipboard && typeof navigator.clipboard.writeText === "function" && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(value);
      return;
    } catch (_) {
      // Fall through to execCommand fallback (permission denied, unfocused, WebKit).
    }
  }
  const mount =
    (targetEl && typeof targetEl.closest === "function" && targetEl.closest("dialog[open]")) ||
    document.querySelector("dialog[open]") ||
    document.body;
  const prevActive = document.activeElement;
  const ta = document.createElement("textarea");
  ta.value = value;
  ta.setAttribute("readonly", "");
  ta.style.position = "fixed";
  ta.style.top = "-9999px";
  ta.style.left = "-9999px";
  ta.style.opacity = "0";
  mount.appendChild(ta);
  try {
    if (typeof ta.focus === "function") ta.focus({ preventScroll: true });
    ta.select();
    if (typeof ta.setSelectionRange === "function") {
      ta.setSelectionRange(0, ta.value.length);
    }
    if (!document.execCommand("copy")) {
      throw new Error("copy command rejected");
    }
  } finally {
    ta.remove();
    if (prevActive && typeof prevActive.focus === "function") {
      try {
        prevActive.focus({ preventScroll: true });
      } catch (_) {
        /* ignore focus restore errors */
      }
    }
  }
}

export async function api(path, options = {}) {
  const { redirectOn401 = true, ...fetchOpts } = options;
  const opts = { credentials: "same-origin", ...fetchOpts };
  if (opts.body !== undefined && typeof opts.body !== "string") {
    opts.body = JSON.stringify(opts.body);
  }
  const headers = { ...(opts.headers || {}) };
  if (opts.body !== undefined && !headers["Content-Type"]) {
    headers["Content-Type"] = "application/json";
  }
  const activeWs = getActiveWorkspace();
  if (activeWs && !headers["X-Workspace"]) {
    headers["X-Workspace"] = activeWs;
  }
  opts.headers = headers;
  const res = await fetch("/api" + path, opts);
  if (res.status === 401 && redirectOn401) {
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

// --- Toast Notifications ---------------------------------------------------

const TOAST_SUCCESS_RE = /\b(saved|updated|deleted|removed|renamed|created|uploaded|cleared|copied|restarted|synced|stopped)\b/i;
let lastToastMsg = "";
let lastToastAt = 0;

function ensureToastLayer(stack) {
  if (!stack) return;
  if (typeof stack.showPopover === "function") {
    try {
      if (!stack.matches(":popover-open")) stack.showPopover();
    } catch (_) {
      // Fallback to regular fixed positioning if popover is unsupported.
    }
  }
}

export function showToast(msg, type = "info", durationMs) {
  const text = String(msg || "").trim();
  if (!text) return;
  const now = Date.now();
  if (text === lastToastMsg && now - lastToastAt < 800) return;
  lastToastMsg = text;
  lastToastAt = now;

  const stack = $("toastStack");
  if (!stack) return;
  ensureToastLayer(stack);

  while (stack.children.length >= 4) {
    const oldest = stack.firstElementChild;
    if (oldest._dismissTimer) {
      clearTimeout(oldest._dismissTimer);
      oldest._dismissTimer = null;
    }
    oldest.remove();
  }

  const toast = document.createElement("div");
  toast.className = "toast toast-" + type;
  toast.setAttribute("role", type === "error" ? "alert" : "status");

  const dot = document.createElement("span");
  dot.className = "toast-dot";
  dot.setAttribute("aria-hidden", "true");

  const body = document.createElement("span");
  body.className = "toast-text";
  body.textContent = text;

  toast.append(dot, body);

  const dismiss = () => {
    if (toast._dismissTimer) {
      clearTimeout(toast._dismissTimer);
      toast._dismissTimer = null;
    }
    if (toast.classList.contains("toast-out")) return;
    toast.classList.add("toast-out");
    setTimeout(() => {
      toast.remove();
      if (stack.children.length === 0 && typeof stack.hidePopover === "function") {
        try {
          if (stack.matches(":popover-open")) stack.hidePopover();
        } catch (_) {}
      }
    }, 180);
  };

  toast.addEventListener("click", dismiss);
  stack.appendChild(toast);

  const ttl = durationMs || (type === "error" ? 4500 : 2800);
  toast._dismissTimer = setTimeout(dismiss, ttl);
}

// --- Status & Formatters --------------------------------------------------

export function setStatus(msg, isError = false) {
  const el = $("status");
  el.textContent = msg;
  el.classList.toggle("error", isError);
  const text = String(msg || "").trim();
  if (!text) return;
  if (isError) {
    showToast(text, "error");
    return;
  }
  // Skip transient in-progress status lines (e.g. "switching…", "loading...").
  if (text.endsWith("…") || text.endsWith("...")) return;
  if (TOAST_SUCCESS_RE.test(text)) {
    showToast(text, "success");
  }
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
const SIDEBAR_WIDTH_KEY = "ngodingmcp.sidebarWidth";
const SIDEBAR_DEFAULT_WIDTH = 300;
const SIDEBAR_MIN_WIDTH = 180;
const SIDEBAR_MAX_WIDTH = 520;
const mobileMedia = window.matchMedia ? window.matchMedia("(max-width: 720px)") : null;

function clampSidebarWidth(width) {
  const maxWidth = Math.min(SIDEBAR_MAX_WIDTH, Math.max(SIDEBAR_MIN_WIDTH, Math.floor(window.innerWidth * 0.55)));
  return Math.max(SIDEBAR_MIN_WIDTH, Math.min(maxWidth, Math.round(width)));
}

export function setSidebarWidth(width, remember = true) {
  const clamped = clampSidebarWidth(width);
  $("layout").style.setProperty("--sidebar-width", `${clamped}px`);
  const resizer = $("sidebarResizer");
  if (resizer) resizer.setAttribute("aria-valuenow", String(clamped));
  if (remember) {
    try {
      localStorage.setItem(SIDEBAR_WIDTH_KEY, String(clamped));
    } catch (_) {
      /* storage blocked */
    }
  }
  return clamped;
}

export function isMobileViewport() {
  return mobileMedia ? mobileMedia.matches : window.innerWidth <= 720;
}

export function setSidebarCollapsed(collapsed, remember = true) {
  $("layout").classList.toggle("sidebar-collapsed", collapsed);
  const btn = $("btnSidebar");
  btn.setAttribute("aria-expanded", String(!collapsed));
  btn.title = (collapsed ? "Show sidebar" : "Hide sidebar") + " (Ctrl+B)";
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
  try {
    const savedWidth = Number(localStorage.getItem(SIDEBAR_WIDTH_KEY));
    if (Number.isFinite(savedWidth) && savedWidth > 0) {
      setSidebarWidth(savedWidth, false);
    }
  } catch (_) {
    /* storage blocked */
  }
  setSidebarCollapsed(collapsed, false);
  const resizer = $("sidebarResizer");
  if (resizer) {
    let activePointerId = null;
    resizer.addEventListener("pointerdown", (ev) => {
      if (isMobileViewport() || $("layout").classList.contains("sidebar-collapsed")) return;
      activePointerId = ev.pointerId;
      resizer.setPointerCapture(ev.pointerId);
      $("layout").classList.add("sidebar-resizing");
      ev.preventDefault();
    });
    resizer.addEventListener("pointermove", (ev) => {
      if (activePointerId !== ev.pointerId) return;
      const rect = $("layout").getBoundingClientRect();
      setSidebarWidth(ev.clientX - rect.left, false);
    });
    const endResize = (ev) => {
      if (activePointerId !== ev.pointerId) return;
      activePointerId = null;
      $("layout").classList.remove("sidebar-resizing");
      const current = parseInt($("layout").style.getPropertyValue("--sidebar-width"), 10);
      if (Number.isFinite(current)) {
        setSidebarWidth(current, true);
      }
    };
    resizer.addEventListener("pointerup", endResize);
    resizer.addEventListener("pointercancel", endResize);
    resizer.addEventListener("dblclick", () => {
      setSidebarWidth(SIDEBAR_DEFAULT_WIDTH, true);
    });
    resizer.addEventListener("keydown", (ev) => {
      if (isMobileViewport() || $("layout").classList.contains("sidebar-collapsed")) return;
      const current = parseInt($("layout").style.getPropertyValue("--sidebar-width"), 10) || SIDEBAR_DEFAULT_WIDTH;
      let next = current;
      if (ev.key === "ArrowLeft") next = current - 16;
      else if (ev.key === "ArrowRight") next = current + 16;
      else if (ev.key === "Home") next = SIDEBAR_MIN_WIDTH;
      else if (ev.key === "End") next = SIDEBAR_MAX_WIDTH;
      else return;
      ev.preventDefault();
      setSidebarWidth(next, true);
    });
  }
  requestAnimationFrame(() => {
    $("layout").style.transition = "";
  });
}
