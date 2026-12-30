// logs.js — Activity & Connection Logs modal backed by GET /api/logs and
// SSE stream GET /api/logs/stream.

import { $, api, ctx } from "./core.js";

const MAX_ENTRIES = 300;

const logState = {
  entries: [],
  seenSeqs: new Set(),
  filter: "all",
  query: "",
  paused: false,
  source: null,
  statusLevel: "ok", // ok | warn | error
  loadError: "",
};

function formatTime(iso) {
  if (!iso) return "--:--:--";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return String(iso).slice(11, 19) || "--:--:--";
  return d.toLocaleTimeString([], { hour12: false, hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function categoryLabel(cat) {
  switch ((cat || "").toLowerCase()) {
    case "mcp": return "MCP";
    case "oauth": return "AUTH";
    case "http": return "HTTP";
    default: return "SYS";
  }
}

function normalizeLevel(lvl) {
  const l = (lvl || "info").toLowerCase();
  if (l === "error" || l === "warn" || l === "debug") return l;
  return "info";
}

function updateStatusDot() {
  const dot = $("logsStatusDot");
  if (!dot) return;
  dot.classList.toggle("is-error", logState.statusLevel === "error");
  dot.classList.toggle("is-warn", logState.statusLevel === "warn");
}

function noteStatusLevel(level) {
  if (level === "error") {
    logState.statusLevel = "error";
    updateStatusDot();
  } else if (level === "warn" && logState.statusLevel !== "error") {
    logState.statusLevel = "warn";
    updateStatusDot();
  }
}

function matchesFilter(entry) {
  const cat = (entry.category || "system").toLowerCase();
  const lvl = normalizeLevel(entry.level);
  if (logState.filter === "mcp" && cat !== "mcp") return false;
  if (logState.filter === "oauth" && cat !== "oauth") return false;
  if (logState.filter === "http" && cat !== "http") return false;
  if (logState.filter === "errors" && lvl !== "warn" && lvl !== "error") return false;

  const q = logState.query;
  if (!q) return true;
  if ((entry.msg || "").toLowerCase().includes(q)) return true;
  if (cat.includes(q) || lvl.includes(q)) return true;
  if (entry.attrs && typeof entry.attrs === "object") {
    try {
      return JSON.stringify(entry.attrs).toLowerCase().includes(q);
    } catch {
      return false;
    }
  }
  return false;
}

function addEntry(entry) {
  if (!entry || typeof entry !== "object") return false;
  const seq = Number(entry.seq) || 0;
  if (seq > 0 && logState.seenSeqs.has(seq)) return false;
  if (seq > 0) logState.seenSeqs.add(seq);

  logState.entries.push(entry);
  if (logState.entries.length > MAX_ENTRIES) {
    const removed = logState.entries.splice(0, logState.entries.length - MAX_ENTRIES);
    for (const r of removed) {
      if (r && r.seq) logState.seenSeqs.delete(Number(r.seq));
    }
  }
  noteStatusLevel(normalizeLevel(entry.level));
  return true;
}

function formatDuration(raw) {
  const ns = Number(raw);
  if (!Number.isFinite(ns) || ns < 0) return String(raw);
  if (ns === 0) return "0 ms";
  const ms = ns / 1e6;
  if (ms >= 1000) return `${(ms / 1000).toFixed(2)} s`;
  if (ms >= 1) return `${ms % 1 === 0 ? ms.toFixed(0) : ms.toFixed(1)} ms`;
  return `${Math.round(ns / 1e3)} µs`;
}

function shortUserAgent(uaFull) {
  const s = String(uaFull || "");
  if (/Edg\//i.test(s)) return "Edge";
  if (/OPR\/|Opera/i.test(s)) return "Opera";
  if (/Chrome\/|CriOS\//i.test(s)) return "Chrome";
  if (/Firefox\/|FxiOS\//i.test(s)) return "Firefox";
  if (/Safari\//i.test(s)) return "Safari";
  if (/curl\//i.test(s)) return "curl";
  if (/Go-http-client/i.test(s)) return "Go";
  return s.split(/\s+/)[0].slice(0, 24);
}

function createBadge(text, className) {
  const span = document.createElement("span");
  span.className = className;
  span.textContent = text;
  return span;
}

function updateLogsStats() {
  const evEl = $("logsStatEvents");
  const mcpEl = $("logsStatMcp");
  const warnEl = $("logsStatWarn");
  const errEl = $("logsStatErr");
  const errCount = logState.entries.filter((e) => normalizeLevel(e.level) === "error").length;
  if (evEl) evEl.textContent = String(logState.entries.length);
  if (mcpEl) mcpEl.textContent = String(logState.entries.filter((e) => (e.category || "").toLowerCase() === "mcp").length);
  if (warnEl) warnEl.textContent = String(logState.entries.filter((e) => normalizeLevel(e.level) === "warn").length);
  if (errEl) errEl.textContent = String(errCount);
  const pill = $("hubLogsBadge");
  if (pill) {
    pill.classList.toggle("hidden", errCount <= 0);
    pill.textContent = errCount > 99 ? "99+" : String(errCount);
  }
}

const MUTATION_TOOLS = new Set([
  "write_file", "edit_file", "replace_lines", "replace_text",
  "insert_text", "delete_lines", "apply_patch", "delete_path",
]);

function buildRow(entry) {
  const lvl = normalizeLevel(entry.level);
  const cat = (entry.category || "system").toLowerCase();
  const attrs = entry.attrs && typeof entry.attrs === "object" ? entry.attrs : null;
  const hasAttrs = attrs && Object.keys(attrs).length > 0;

  const row = document.createElement("div");
  row.className = `log-row level-${lvl}`;
  if (hasAttrs) row.classList.add("is-expandable");

  const main = document.createElement("div");
  main.className = "log-row-main";

  const timeEl = document.createElement("span");
  timeEl.className = "log-time";
  timeEl.textContent = formatTime(entry.time);

  const catEl = createBadge(categoryLabel(cat), `log-cat cat-${cat}`);

  const msgEl = document.createElement("span");
  msgEl.className = "log-msg";
  if (cat === "http" && attrs && (attrs.method || attrs.path)) {
    msgEl.textContent = [attrs.method, attrs.path].filter(Boolean).join(" ");
  } else {
    msgEl.textContent = entry.msg || "";
  }

  main.append(timeEl, catEl, msgEl);

  const meta = document.createElement("span");
  meta.className = "log-meta";
  if (attrs && attrs.ip) {
    const ipBadge = createBadge(String(attrs.ip), "log-pill");
    ipBadge.title = attrs.remote ? `Source IP (remote: ${attrs.remote})` : "Source IP";
    meta.append(ipBadge);
  }
  if (attrs && attrs.ua) {
    const uaFull = String(attrs.ua);
    const uaShort = shortUserAgent(uaFull);
    const uaBadge = createBadge(uaShort, "log-pill");
    uaBadge.title = uaFull;
    meta.append(uaBadge);
  }
  if (attrs && attrs.status != null) {
    const code = Number(attrs.status);
    const cls = code >= 500 ? "is-err" : code >= 400 ? "is-warn" : "is-ok";
    meta.append(createBadge(String(attrs.status), `log-pill ${cls}`));
  }
  if (attrs && attrs.duration != null) {
    const durBadge = createBadge(formatDuration(attrs.duration), "log-pill");
    durBadge.title = `${attrs.duration} ns`;
    meta.append(durBadge);
  }
  if (attrs && (attrs.content_tokens != null || attrs.structured_tokens != null)) {
    const ct = Number(attrs.content_tokens) || 0;
    const st = Number(attrs.structured_tokens) || 0;
    const total = ct + st;
    if (total > 0) {
      const tokBadge = createBadge(`~${total} tok`, "log-pill");
      tokBadge.title = "Estimated tokens";
      meta.append(tokBadge);
    }
  }
  if (meta.childNodes.length > 0) main.append(meta);

  row.append(main);

  if (hasAttrs) {
    const detail = document.createElement("pre");
    detail.className = "log-detail";
    try {
      detail.textContent = JSON.stringify(attrs, null, 2);
    } catch {
      detail.textContent = String(attrs);
    }
    row.append(detail);
    if (cat === "mcp" && attrs.path && (!attrs.tool || MUTATION_TOOLS.has(String(attrs.tool)))) {
      const jump = document.createElement("button");
      jump.type = "button";
      jump.className = "log-jump-btn";
      jump.textContent = `Diff → ${attrs.path}`;
      jump.addEventListener("click", (ev) => {
        ev.stopPropagation();
        if (ctx.jumpToMcpFileDiff) ctx.jumpToMcpFileDiff(String(attrs.path));
      });
      row.append(jump);
    }
    main.addEventListener("click", () => {
      row.classList.toggle("is-expanded");
    });
  }

  return row;
}

function renderLogs() {
  updateLogsStats();
  const list = $("logsList");
  if (!list) return;
  const follow = $("logsFollow") ? $("logsFollow").checked : true;

  list.textContent = "";
  if (logState.loadError && logState.entries.length === 0) {
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = `Failed to load logs: ${logState.loadError}`;
    list.append(empty);
    return;
  }
  const visible = logState.entries.filter(matchesFilter);
  if (visible.length === 0) {
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = logState.entries.length === 0
      ? "No logs."
      : "No matches.";
    list.append(empty);
    return;
  }

  const frag = document.createDocumentFragment();
  for (const e of visible) frag.append(buildRow(e));
  list.append(frag);

  if (follow) {
    list.scrollTop = list.scrollHeight;
  }
}

function appendRowIfVisible(entry) {
  const list = $("logsList");
  if (!list) return;
  if (!matchesFilter(entry)) return;

  const empty = list.querySelector(".logs-empty");
  if (empty) empty.remove();

  list.append(buildRow(entry));
  while (list.children.length > MAX_ENTRIES) {
    list.firstElementChild.remove();
  }
  if ($("logsFollow") && $("logsFollow").checked) {
    list.scrollTop = list.scrollHeight;
  }
}

export function closeLogsStream() {
  if (logState.source) {
    logState.source.close();
    logState.source = null;
  }
}

let lastLogsAuthProbe = 0;
let logsResyncSeq = 0;

async function resyncLogsFromServer() {
  const seq = ++logsResyncSeq;
  try {
    const data = await api("/logs?limit=200");
    if (seq !== logsResyncSeq) return;
    if (data && Array.isArray(data.entries)) {
      for (const e of data.entries) addEntry(e);
    }
    logState.loadError = "";
    updateLogsStats();
    renderLogs();
  } catch (_) {
    // Keep the existing entries; the stream will retry.
  }
}

function connectLogsStream() {
  closeLogsStream();
  const src = new EventSource("/api/logs/stream");
  logState.source = src;
  let openedBefore = false;

  src.onmessage = (ev) => {
    let data;
    try {
      data = JSON.parse(ev.data);
    } catch {
      return;
    }
    if (!data || data.op === "hello") return;
    const added = addEntry(data);
    if (added) updateLogsStats();
    if (added && !logState.paused) {
      appendRowIfVisible(data);
    }
  };
  src.onopen = () => {
    const empty = $("logsStatus");
    if (empty && empty.textContent === "Reconnecting…") empty.textContent = "";
    if (openedBefore) resyncLogsFromServer();
    openedBefore = true;
  };
  src.onerror = () => {
    const empty = $("logsStatus");
    if (empty) empty.textContent = "Reconnecting…";
    const now = Date.now();
    if (now - lastLogsAuthProbe > 10000) {
      lastLogsAuthProbe = now;
      fetch("/api/info", { credentials: "same-origin" })
        .then((res) => {
          if (res.status === 401) window.location.assign("/login");
        })
        .catch(() => {});
    }
  };
}

let logsOpenSeq = 0;

export async function openLogsLens() {
  const seq = ++logsOpenSeq;
  const modal = $("activityHistoryModal");
  if (!modal || !modal.open) return;

  // Reset dot when user opens the logs lens.
  logState.statusLevel = "ok";
  updateStatusDot();
  logState.loadError = "";
  logState.entries = [];
  logState.seenSeqs.clear();

  try {
    const data = await api("/logs?limit=200");
    if (seq !== logsOpenSeq) return;
    if (data && Array.isArray(data.entries)) {
      for (const e of data.entries) addEntry(e);
    }
  } catch (err) {
    if (seq !== logsOpenSeq) return;
    logState.loadError = err.message || "request failed";
  }
  if (seq !== logsOpenSeq || !modal.open) return;
  renderLogs();
  connectLogsStream();
}

export function bindLogsListeners() {
  const search = $("logsSearch");
  const btnPause = $("btnLogsPause");
  const btnClear = $("btnLogsClear");

  document.querySelectorAll("[data-log-filter]").forEach((chip) => {
    chip.addEventListener("click", () => {
      logState.filter = chip.getAttribute("data-log-filter") || "all";
      document.querySelectorAll("[data-log-filter]").forEach((c) => {
        const active = c === chip;
        c.classList.toggle("is-active", active);
        c.setAttribute("aria-selected", active ? "true" : "false");
      });
      renderLogs();
    });
  });

  if (search) {
    let logSearchTimer = null;
    search.addEventListener("input", () => {
      logState.query = search.value.trim().toLowerCase();
      if (logSearchTimer) clearTimeout(logSearchTimer);
      logSearchTimer = setTimeout(() => {
        logSearchTimer = null;
        renderLogs();
      }, 120);
    });
  }

  if (btnPause) {
    btnPause.addEventListener("click", () => {
      logState.paused = !logState.paused;
      btnPause.textContent = logState.paused ? "Resume" : "Pause";
      btnPause.classList.toggle("is-active", logState.paused);
      const dot = $("hubLiveDot");
      const lbl = $("hubLiveLabel");
      if (dot) dot.classList.toggle("is-paused", logState.paused);
      if (lbl) lbl.textContent = logState.paused ? "Paused" : "Live";
      if (!logState.paused) renderLogs();
    });
  }

  if (btnClear) {
    btnClear.addEventListener("click", () => {
      logState.entries = [];
      logState.seenSeqs.clear();
      logState.statusLevel = "ok";
      updateStatusDot();
      renderLogs();
    });
  }
}
