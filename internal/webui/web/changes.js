// changes.js — Code Changes & Diff History modal backed by GET /api/changes,
// GET /api/changes/{id}, and DELETE /api/changes.

import { $, api, setStatus, ctx, getActiveWorkspace } from "./core.js";
import { uiConfirm } from "./dialog.js";

const recentFileBadges = new Map(); // path -> "M" | "N"
const UNREAD_STORAGE_KEY = "ngodingmcp.unreadChanges";

function workspaceKey() {
  return getActiveWorkspace() || "__default__";
}

function readUnreadMap() {
  try {
    const raw = localStorage.getItem(UNREAD_STORAGE_KEY);
    if (!raw) return {};
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === "object" ? parsed : {};
  } catch (_) {
    return {};
  }
}

function loadUnreadCount() {
  const map = readUnreadMap();
  const n = Number(map[workspaceKey()]);
  return Number.isFinite(n) && n > 0 ? Math.floor(n) : 0;
}

function saveUnreadCount() {
  try {
    const map = readUnreadMap();
    const key = workspaceKey();
    if (unreadCount <= 0) {
      delete map[key];
    } else {
      map[key] = unreadCount;
    }
    localStorage.setItem(UNREAD_STORAGE_KEY, JSON.stringify(map));
  } catch (_) {
    /* storage blocked */
  }
}

function setUnreadCount(n) {
  unreadCount = Math.max(0, Math.floor(Number(n) || 0));
  saveUnreadCount();
  updateUnreadBadge();
}

let activeFilter = "all";
let searchQuery = "";
let searchOpen = false;
let allChanges = [];
let changesList = [];
let selectedId = null;
let selectedDetail = null;
let unreadCount = loadUnreadCount();

function splitFilePath(p) {
  const s = String(p || "");
  const idx = s.lastIndexOf("/");
  if (idx === -1) return { dir: "", name: s };
  return { dir: s.slice(0, idx + 1), name: s.slice(idx + 1) };
}

function setChangesSearchOpen(open, focusInput) {
  searchOpen = Boolean(open);
  const toolbar = $("changesToolbar");
  const toggleBtn = $("btnChangesSearchToggle");
  const input = $("changesFilterInput");
  if (toolbar) toolbar.classList.toggle("search-open", searchOpen);
  if (toggleBtn) toggleBtn.setAttribute("aria-expanded", String(searchOpen));
  if (searchOpen && focusInput && input) input.focus();
}

function updateFilterChips() {
  const counts = { all: allChanges.length, edit: 0, create: 0, delete: 0 };
  for (const chg of allChanges) {
    if (chg.op === "edit" || chg.op === "create" || chg.op === "delete") {
      counts[chg.op]++;
    }
  }
  const labels = { all: "All", edit: "Edit", create: "Create", delete: "Delete" };
  document.querySelectorAll(".changes-chip").forEach((chip) => {
    const key = chip.dataset.changeFilter || "all";
    const n = counts[key] ?? 0;
    chip.textContent = `${labels[key] || key} (${n})`;
    chip.classList.toggle("is-empty", key !== "all" && n === 0);
  });
}

function applyChangesFilter() {
  const q = searchQuery.trim().toLowerCase();
  changesList = allChanges.filter((chg) => {
    if (activeFilter !== "all" && chg.op !== activeFilter) return false;
    if (!q) return true;
    const hay = `${chg.path || ""} ${chg.oldPath || ""} ${chg.op || ""} ${chg.source || ""}`.toLowerCase();
    return hay.includes(q);
  });
  updateFilterChips();
  renderTimeline();
  if (selectedId && !changesList.some((c) => c.id === selectedId)) {
    selectedId = null;
    selectedDetail = null;
    renderDiffView(null);
  }
}

export function getTreeChangeBadge(path) {
  return recentFileBadges.get(path) || "";
}

export function clearTreeChangeBadge(path) {
  recentFileBadges.delete(path);
}

function updateUnreadBadge() {
  const el = $("changesBadge");
  if (!el) return;
  if (unreadCount <= 0) {
    el.classList.add("hidden");
    el.textContent = "0";
  } else {
    el.classList.remove("hidden");
    el.textContent = unreadCount > 99 ? "99+" : String(unreadCount);
  }
}

function formatRelTime(iso) {
  if (!iso) return "";
  const t = new Date(iso).getTime();
  if (Number.isNaN(t)) return "";
  const sec = Math.max(0, Math.floor((Date.now() - t) / 1000));
  if (sec < 5) return "just now";
  if (sec < 60) return `${sec}s ago`;
  const min = Math.floor(sec / 60);
  if (min < 60) return `${min}m ago`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h ago`;
  return `${Math.floor(hr / 24)}d ago`;
}

function isRelocateOp(op) {
  return op === "rename" || op === "move" || op === "copy";
}

function opGlyph(op) {
  switch (op) {
    case "create": return "＋";
    case "edit": return "✎";
    case "delete": return "🗑";
    case "rename": return "→";
    case "move": return "↪";
    case "copy": return "⎘";
    case "mkdir": return "📁";
    default: return "•";
  }
}

function renderTimeline() {
  const listEl = $("changesTimeline");
  if (!listEl) return;
  if (!changesList.length) {
    listEl.textContent = "";
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = allChanges.length ? "No changes match your filter." : "No code changes recorded yet.";
    listEl.appendChild(empty);
    return;
  }
  const frag = document.createDocumentFragment();
  for (const chg of changesList) {
    const opType = chg.op || "edit";
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = `change-item change-item-${opType}` + (chg.id === selectedId ? " is-selected" : "");
    btn.dataset.id = chg.id;

    const hasPair = isRelocateOp(opType) && chg.oldPath;
    const fullPath = hasPair ? `${chg.oldPath} → ${chg.path}` : chg.path;
    const { dir, name } = splitFilePath(chg.path);

    const fileRow = document.createElement("div");
    fileRow.className = "change-file-row";
    const fileName = document.createElement("span");
    fileName.className = "change-filename";
    fileName.textContent = hasPair ? fullPath : (name || chg.path);
    fileName.title = fullPath;
    fileRow.appendChild(fileName);

    const time = document.createElement("span");
    time.className = "change-time";
    time.textContent = formatRelTime(chg.time);
    fileRow.appendChild(time);

    btn.appendChild(fileRow);

    if (dir && !hasPair) {
      const dirEl = document.createElement("div");
      dirEl.className = "change-dir";
      dirEl.textContent = dir;
      dirEl.title = fullPath;
      btn.appendChild(dirEl);
    }

    const meta = document.createElement("div");
    meta.className = "change-meta-row";

    const opLabel = document.createElement("span");
    opLabel.className = `change-op change-op-${opType}`;
    opLabel.textContent = opType;
    meta.appendChild(opLabel);

    const src = document.createElement("span");
    src.className = `change-src change-src-${chg.source || "mcp"}`;
    src.textContent = chg.source === "webui" ? "Web UI" : "MCP";
    meta.appendChild(src);

    const stats = document.createElement("span");
    stats.className = "change-stats";
    if (chg.added > 0) {
      const add = document.createElement("span");
      add.className = "diff-stat-add";
      add.textContent = `+${chg.added}`;
      stats.appendChild(add);
    }
    if (chg.removed > 0) {
      const rem = document.createElement("span");
      rem.className = "diff-stat-rem";
      rem.textContent = `-${chg.removed}`;
      stats.appendChild(rem);
    }
    if (chg.binary) {
      const bin = document.createElement("span");
      bin.className = "change-trunc";
      bin.textContent = "binary";
      stats.appendChild(bin);
    }
    if (chg.truncated) {
      const tr = document.createElement("span");
      tr.className = "change-trunc";
      tr.textContent = "truncated";
      stats.appendChild(tr);
    }
    if (stats.childNodes.length > 0) meta.appendChild(stats);

    btn.appendChild(meta);
    btn.addEventListener("click", () => selectChange(chg.id));
    frag.appendChild(btn);
  }
  listEl.textContent = "";
  listEl.appendChild(frag);
}

function renderDiffView(detail) {
  const titleEl = $("changesDetailTitle");
  const metaEl = $("changesDetailMeta");
  const diffEl = $("changesDiffView");
  const btnCopy = $("btnChangesCopy");
  const btnOpen = $("btnChangesOpen");
  if (!titleEl || !diffEl) return;

  if (!detail) {
    titleEl.textContent = "Select a change";
    if (metaEl) metaEl.textContent = "";
    if (btnCopy) btnCopy.classList.add("hidden");
    if (btnOpen) btnOpen.classList.add("hidden");
    diffEl.textContent = "";
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = "Select a change from the timeline to inspect its diff.";
    diffEl.appendChild(empty);
    return;
  }

  titleEl.textContent = isRelocateOp(detail.op) && detail.oldPath
    ? `${detail.oldPath} → ${detail.path}`
    : detail.path;
  titleEl.title = titleEl.textContent;

  if (metaEl) {
    metaEl.textContent = "";
    const srcLabel = detail.source === "webui" ? "Web UI" : "MCP";
    const rel = formatRelTime(detail.time);
    const info = document.createElement("span");
    info.textContent = `${detail.op || "edit"} · ${srcLabel}${rel ? " · " + rel : ""}`;
    metaEl.appendChild(info);
    if (detail.added > 0) {
      const add = document.createElement("span");
      add.className = "diff-stat-add";
      add.textContent = `+${detail.added}`;
      metaEl.appendChild(add);
    }
    if (detail.removed > 0) {
      const rem = document.createElement("span");
      rem.className = "diff-stat-rem";
      rem.textContent = `-${detail.removed}`;
      metaEl.appendChild(rem);
    }
  }

  if (btnCopy) {
    btnCopy.classList.toggle("hidden", !detail.diff);
  }
  if (btnOpen) {
    const canOpen = detail.op !== "delete" && detail.op !== "mkdir" && !!detail.path;
    btnOpen.classList.toggle("hidden", !canOpen);
  }

  if (!detail.diff) {
    const msg = detail.op === "rename"
      ? `Renamed from ${detail.oldPath || "?"} to ${detail.path}.`
      : detail.op === "move"
        ? `Moved from ${detail.oldPath || "?"} to ${detail.path}.`
        : detail.op === "copy"
          ? `Copied from ${detail.oldPath || "?"} to ${detail.path}.`
          : detail.op === "mkdir"
        ? `Created directory ${detail.path}.`
        : detail.binary
          ? "Binary file changed — text diff is not available."
          : "No text diff available (empty or protected file).";
    diffEl.textContent = "";
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = msg;
    diffEl.appendChild(empty);
    return;
  }

  const lines = detail.diff.split("\n");
  const pre = document.createElement("div");
  pre.className = "diff-lines";
  let oldLn = null;
  let newLn = null;

  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (i === lines.length - 1 && line === "") continue;
    // Hide redundant --- / +++ git headers (kept in Copy diff).
    if (line.startsWith("--- ") || line.startsWith("+++ ")) continue;

    if (line.startsWith("@@")) {
      const m = line.match(/@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)(?:,\d+)?\s+@@/);
      if (m) {
        oldLn = parseInt(m[1], 10);
        newLn = parseInt(m[2], 10);
      }
      const row = document.createElement("div");
      row.className = "diff-line diff-hunk";
      row.textContent = line;
      pre.appendChild(row);
      continue;
    }

    const row = document.createElement("div");
    let cls = "diff-line diff-ctx";
    let oldText = "";
    let newText = "";
    if (line.startsWith("+")) {
      cls = "diff-line diff-add";
      if (newLn !== null) newText = String(newLn++);
    } else if (line.startsWith("-")) {
      cls = "diff-line diff-rem";
      if (oldLn !== null) oldText = String(oldLn++);
    } else {
      if (oldLn !== null) oldText = String(oldLn++);
      if (newLn !== null) newText = String(newLn++);
    }
    row.className = cls;

    const gOld = document.createElement("span");
    gOld.className = "diff-ln";
    gOld.textContent = oldText;
    const gNew = document.createElement("span");
    gNew.className = "diff-ln";
    gNew.textContent = newText;
    const code = document.createElement("span");
    code.className = "diff-code";
    code.textContent = line || " ";

    row.append(gOld, gNew, code);
    pre.appendChild(row);
  }
  diffEl.textContent = "";
  diffEl.appendChild(pre);
}

let changeDetailSeq = 0;
let changesLoadSeq = 0;
let changesRefreshTimer = null;

async function selectChange(id) {
  const seq = ++changeDetailSeq;
  selectedId = id;
  renderTimeline();
  const split = $("changesSplit");
  if (split) split.classList.add("has-selection");
  try {
    const detail = await api("/changes/" + encodeURIComponent(id));
    if (seq !== changeDetailSeq || selectedId !== id) return;
    selectedDetail = detail;
    renderDiffView(detail);
    if (unreadCount > 0) setUnreadCount(0);
  } catch (err) {
    if (seq !== changeDetailSeq || selectedId !== id) return;
    selectedDetail = null;
    renderDiffView(null);
    setStatus("changes: " + err.message, true);
  }
}

export async function loadChanges() {
  const seq = ++changesLoadSeq;
  try {
    const data = await api("/changes?limit=100");
    if (seq !== changesLoadSeq) return;
    allChanges = Array.isArray(data.changes) ? data.changes : [];
    applyChangesFilter();
    if (allChanges.length === 0 && unreadCount > 0) {
      setUnreadCount(0);
    } else if (!selectedId && changesList.length > 0 && window.innerWidth > 720) {
      await selectChange(changesList[0].id);
    }
  } catch (err) {
    if (seq !== changesLoadSeq) return;
    setStatus("changes: " + err.message, true);
  }
}

export function notifyWorkspaceChangeEvent(ev) {
  if (!ev || !ev.path) return;
  if (ev.op === "write") {
    recentFileBadges.set(ev.path, "M");
  } else if (ev.op === "delete") {
    recentFileBadges.delete(ev.path);
  } else if ((ev.op === "rename" || ev.op === "move") && (ev.from || ev.oldPath)) {
    recentFileBadges.delete(ev.from || ev.oldPath);
    recentFileBadges.set(ev.path, "M");
  } else if (ev.op === "copy") {
    recentFileBadges.set(ev.path, "M");
  }

  const modal = $("changesModal");
  if (modal && modal.open) {
    clearTimeout(changesRefreshTimer);
    changesRefreshTimer = setTimeout(() => {
      changesRefreshTimer = null;
      loadChanges();
    }, 250);
  } else {
    setUnreadCount(unreadCount + 1);
  }
}

export function resetChanges() {
  allChanges = [];
  changesList = [];
  selectedId = null;
  selectedDetail = null;
  recentFileBadges.clear();
  unreadCount = loadUnreadCount();
  updateUnreadBadge();
  const split = $("changesSplit");
  if (split) split.classList.remove("has-selection");
  const modal = $("changesModal");
  if (modal && modal.open) {
    loadChanges();
  } else {
    updateFilterChips();
    renderTimeline();
    renderDiffView(null);
  }
}

export async function openChangesModal() {
  const modal = $("changesModal");
  if (!modal) return;
  searchQuery = "";
  const input = $("changesFilterInput");
  if (input) input.value = "";
  setChangesSearchOpen(false, false);
  if (!modal.open) modal.showModal();
  await loadChanges();
}

export function bindChanges() {
  unreadCount = loadUnreadCount();
  updateUnreadBadge();
  const btnOpen = $("btnChanges");
  const btnClose = $("btnCloseChanges");
  const modal = $("changesModal");
  const btnRefresh = $("btnChangesRefresh");
  const btnClear = $("btnChangesClear");
  const btnBack = $("btnChangesBack");
  const btnCopy = $("btnChangesCopy");
  const btnOpenFile = $("btnChangesOpen");

  if (btnOpen) btnOpen.addEventListener("click", openChangesModal);
  if (btnClose && modal) btnClose.addEventListener("click", () => modal.close());
  if (btnRefresh) btnRefresh.addEventListener("click", loadChanges);
  if (btnBack) {
    btnBack.addEventListener("click", () => {
      const split = $("changesSplit");
      if (split) split.classList.remove("has-selection");
    });
  }
  if (btnClear) {
    btnClear.addEventListener("click", async () => {
      const ok = await uiConfirm("Clear all recorded code change history?", { title: "Clear Changes" });
      if (!ok) return;
      try {
        await api("/changes", { method: "DELETE" });
        allChanges = [];
        changesList = [];
        selectedId = null;
        selectedDetail = null;
        recentFileBadges.clear();
        setUnreadCount(0);
        updateFilterChips();
        renderTimeline();
        renderDiffView(null);
        setStatus("change history cleared");
      } catch (err) {
        setStatus("changes: " + err.message, true);
      }
    });
  }
  if (btnCopy) {
    btnCopy.addEventListener("click", async () => {
      if (!selectedDetail || !selectedDetail.diff) return;
      try {
        await navigator.clipboard.writeText(selectedDetail.diff);
        setStatus("diff copied to clipboard");
      } catch (_) {
        setStatus("failed to copy diff", true);
      }
    });
  }
  if (btnOpenFile) {
    btnOpenFile.addEventListener("click", async () => {
      if (!selectedDetail || !selectedDetail.path) return;
      if (modal && modal.open) modal.close();
      if (ctx.openFile) await ctx.openFile(selectedDetail.path);
    });
  }

  const btnSearchToggle = $("btnChangesSearchToggle");
  const filterInput = $("changesFilterInput");
  if (btnSearchToggle) {
    btnSearchToggle.addEventListener("click", () => {
      if (searchOpen && !searchQuery.trim()) setChangesSearchOpen(false, false);
      else setChangesSearchOpen(true, true);
    });
  }
  if (filterInput) {
    filterInput.addEventListener("input", (ev) => {
      searchQuery = ev.target.value;
      applyChangesFilter();
    });
    filterInput.addEventListener("keydown", (ev) => {
      if (ev.key === "Escape") {
        if (searchQuery) {
          searchQuery = "";
          ev.target.value = "";
          applyChangesFilter();
        }
        setChangesSearchOpen(false, false);
      }
    });
    filterInput.addEventListener("blur", () => {
      if (!searchQuery.trim()) setChangesSearchOpen(false, false);
    });
  }

  document.querySelectorAll(".changes-chip").forEach((chip) => {
    chip.addEventListener("click", () => {
      document.querySelectorAll(".changes-chip").forEach((c) => c.classList.remove("is-active"));
      chip.classList.add("is-active");
      activeFilter = chip.dataset.changeFilter || "all";
      applyChangesFilter();
    });
  });
}
