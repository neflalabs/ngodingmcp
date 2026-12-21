// changes.js — Code Changes & Diff History modal backed by GET /api/changes,
// GET /api/changes/{id}, and DELETE /api/changes.

import { $, api, setStatus, ctx } from "./core.js";
import { uiConfirm } from "./dialog.js";

const recentFileBadges = new Map(); // path -> "M" | "N"

let activeFilter = "all";
let changesList = [];
let selectedId = null;
let selectedDetail = null;
let unreadCount = 0;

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

function opGlyph(op) {
  switch (op) {
    case "create": return "＋";
    case "edit": return "✎";
    case "delete": return "🗑";
    case "rename": return "→";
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
    empty.textContent = "No code changes recorded yet.";
    listEl.appendChild(empty);
    return;
  }
  const frag = document.createDocumentFragment();
  for (const chg of changesList) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "change-item" + (chg.id === selectedId ? " is-selected" : "");
    btn.dataset.id = chg.id;

    const top = document.createElement("div");
    top.className = "change-item-top";

    const op = document.createElement("span");
    op.className = `change-op change-op-${chg.op || "edit"}`;
    op.textContent = `${opGlyph(chg.op)} ${chg.op || "change"}`;
    top.appendChild(op);

    const src = document.createElement("span");
    src.className = `change-src change-src-${chg.source || "mcp"}`;
    src.textContent = chg.source === "webui" ? "Web UI" : "MCP";
    top.appendChild(src);

    const time = document.createElement("span");
    time.className = "change-time";
    time.textContent = formatRelTime(chg.time);
    top.appendChild(time);

    const pathRow = document.createElement("div");
    pathRow.className = "change-path";
    pathRow.textContent = chg.op === "rename" && chg.oldPath ? `${chg.oldPath} → ${chg.path}` : chg.path;
    pathRow.title = pathRow.textContent;

    const stats = document.createElement("div");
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

    btn.appendChild(top);
    btn.appendChild(pathRow);
    if (stats.childNodes.length > 0) btn.appendChild(stats);
    btn.addEventListener("click", () => selectChange(chg.id));
    frag.appendChild(btn);
  }
  listEl.textContent = "";
  listEl.appendChild(frag);
}

function renderDiffView(detail) {
  const titleEl = $("changesDetailTitle");
  const diffEl = $("changesDiffView");
  const btnCopy = $("btnChangesCopy");
  const btnOpen = $("btnChangesOpen");
  if (!titleEl || !diffEl) return;

  if (!detail) {
    titleEl.textContent = "Select a change";
    if (btnCopy) btnCopy.classList.add("hidden");
    if (btnOpen) btnOpen.classList.add("hidden");
    diffEl.textContent = "";
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = "Select a change from the timeline to inspect its diff.";
    diffEl.appendChild(empty);
    return;
  }

  titleEl.textContent = detail.op === "rename" && detail.oldPath
    ? `${detail.oldPath} → ${detail.path}`
    : detail.path;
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
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (i === lines.length - 1 && line === "") continue;
    const row = document.createElement("div");
    let cls = "diff-line diff-ctx";
    if (line.startsWith("+++") || line.startsWith("---")) {
      cls = "diff-line diff-hdr";
    } else if (line.startsWith("@@")) {
      cls = "diff-line diff-hunk";
    } else if (line.startsWith("+")) {
      cls = "diff-line diff-add";
    } else if (line.startsWith("-")) {
      cls = "diff-line diff-rem";
    }
    row.className = cls;
    row.textContent = line || " ";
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
    const opParam = activeFilter && activeFilter !== "all" ? `&op=${encodeURIComponent(activeFilter)}` : "";
    const data = await api(`/changes?limit=100${opParam}`);
    if (seq !== changesLoadSeq) return;
    changesList = Array.isArray(data.changes) ? data.changes : [];
    renderTimeline();
    if (selectedId && !changesList.some((c) => c.id === selectedId)) {
      selectedId = null;
      selectedDetail = null;
      renderDiffView(null);
    }
    if (!selectedId && changesList.length > 0 && window.innerWidth > 720) {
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
  } else if (ev.op === "rename" && (ev.from || ev.oldPath)) {
    recentFileBadges.delete(ev.from || ev.oldPath);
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
    unreadCount++;
    updateUnreadBadge();
  }
}

export function resetChanges() {
  changesList = [];
  selectedId = null;
  selectedDetail = null;
  recentFileBadges.clear();
  unreadCount = 0;
  updateUnreadBadge();
  const split = $("changesSplit");
  if (split) split.classList.remove("has-selection");
  const modal = $("changesModal");
  if (modal && modal.open) {
    loadChanges();
  } else {
    renderTimeline();
    renderDiffView(null);
  }
}

export async function openChangesModal() {
  const modal = $("changesModal");
  if (!modal) return;
  unreadCount = 0;
  updateUnreadBadge();
  if (!modal.open) modal.showModal();
  await loadChanges();
}

export function bindChanges() {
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
        changesList = [];
        selectedId = null;
        selectedDetail = null;
        recentFileBadges.clear();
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

  document.querySelectorAll(".changes-chip").forEach((chip) => {
    chip.addEventListener("click", () => {
      document.querySelectorAll(".changes-chip").forEach((c) => c.classList.remove("is-active"));
      chip.classList.add("is-active");
      activeFilter = chip.dataset.changeFilter || "all";
      loadChanges();
    });
  });
}
