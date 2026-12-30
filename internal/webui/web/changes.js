// changes.js — Unified Activity, Changes & Git Hub (Lens 1: Changes & Git)
// Backed by /api/changes, /api/git/status, /api/git/log, /api/git/show/{ref}, and /api/git/diff.

import { $, api, copyToClipboard, setStatus, ctx, getActiveWorkspace } from "./core.js";
import { uiConfirm } from "./dialog.js";

const recentFileBadges = new Map();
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
  const n = Number(readUnreadMap()[workspaceKey()]);
  return Number.isFinite(n) && n > 0 ? Math.floor(n) : 0;
}

function saveUnreadCount() {
  if (unreadSaveTimer) return;
  unreadSaveTimer = setTimeout(() => {
    unreadSaveTimer = null;
    try {
      const map = readUnreadMap();
      const key = workspaceKey();
      if (unreadCount <= 0) delete map[key];
      else map[key] = unreadCount;
      localStorage.setItem(UNREAD_STORAGE_KEY, JSON.stringify(map));
    } catch (_) { /* storage blocked */ }
  }, 250);
}

function setUnreadCount(n) {
  unreadCount = Math.max(0, Math.floor(Number(n) || 0));
  saveUnreadCount();
  updateUnreadBadge();
}

export function getTreeChangeBadge(path) {
  return recentFileBadges.get(path) || "";
}

export function clearTreeChangeBadge(path) {
  recentFileBadges.delete(path);
}

let unreadCount = loadUnreadCount();
let unreadSaveTimer = null;
let activeLens = "changes"; // "changes" | "git" | "logs"
let lastChangesGroup = "working"; // "working" | "staged" | "mcp"
let lastCommitId = "";
let selectedGroupId = "working"; // "working" | "staged" | "mcp" | "commit:<hash>"
let selectedFileIdx = 0;
let diffMode = "unified"; // "unified" | "split"
let railQuery = "";
let mcpOpFilter = "all";
let mobileView = "files"; // "rail" | "files" | "diff"

let mcpChanges = [];
let gitState = {
  isRepo: false,
  reason: "",
  branch: "",
  upstream: "",
  ahead: 0,
  behind: 0,
  upstreamGone: false,
  detached: false,
  working: [],
  staged: [],
  commits: [],
};
let commitFilesCache = new Map(); // hash -> { commit, files }
let currentDiffText = "";
let currentDiffPath = "";
let currentDiffCanOpen = false;
let hubLoadSeq = 0;
let diffLoadSeq = 0;
let refreshTimer = null;

function splitFilePath(p) {
  const s = String(p || "");
  const idx = s.lastIndexOf("/");
  if (idx === -1) return { dir: "", name: s };
  return { dir: s.slice(0, idx), name: s.slice(idx + 1) };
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

function updateUnreadBadge() {
  const text = unreadCount > 99 ? "99+" : String(unreadCount);
  const el = $("changesBadge");
  if (el) {
    el.classList.toggle("hidden", unreadCount <= 0);
    el.textContent = unreadCount <= 0 ? "0" : text;
  }
  const pill = $("hubChangesBadge");
  if (pill) {
    const gitPending = gitState.working.length + gitState.staged.length;
    const count = gitState.isRepo ? (gitPending || unreadCount) : unreadCount;
    pill.classList.toggle("hidden", count <= 0);
    pill.textContent = count > 99 ? "99+" : String(count);
  }
}

function flagClass(flag) {
  if (flag === "?") return "untracked";
  return flag || "M";
}

function updateHeaderContext() {
  const wsEl = $("hubWsName");
  if (wsEl) wsEl.textContent = getActiveWorkspace() || "workspace";
  const bChip = $("hubBranchChip");
  const bSep = $("hubBranchSep");
  const bLbl = $("hubBranchLabel");
  const bSync = $("hubBranchSync");
  if (bChip && bLbl && bSep) {
    const show = gitState.isRepo && !!gitState.branch;
    bChip.hidden = !show;
    bSep.hidden = !show;
    bChip.classList.toggle("is-detached", show && !!gitState.detached);
    if (show) {
      bLbl.textContent = gitState.branch;
      const tipParts = [gitState.detached ? "Detached HEAD" : `Branch: ${gitState.branch}`];
      if (gitState.upstream) tipParts.push(`Upstream: ${gitState.upstream}`);
      if (bSync) {
        bSync.textContent = "";
        const badges = [];
        if (gitState.detached) {
          badges.push({ text: "detached", cls: "is-detached", title: "HEAD is detached (not on a branch)" });
        } else if (gitState.upstreamGone) {
          badges.push({ text: "gone", cls: "is-gone", title: `Upstream ${gitState.upstream || "branch"} no longer exists on remote` });
          tipParts.push("upstream gone");
        } else if (!gitState.upstream) {
          badges.push({ text: "no upstream", cls: "is-no-upstream", title: "No upstream tracking branch configured" });
          tipParts.push("no upstream tracking branch");
        } else {
          if (gitState.ahead > 0) {
            badges.push({ text: `↑${gitState.ahead}`, cls: "is-ahead", title: `${gitState.ahead} unpushed commit${gitState.ahead === 1 ? "" : "s"} ahead of ${gitState.upstream}` });
            tipParts.push(`${gitState.ahead} ahead (unpushed)`);
          }
          if (gitState.behind > 0) {
            badges.push({ text: `↓${gitState.behind}`, cls: "is-behind", title: `${gitState.behind} commit${gitState.behind === 1 ? "" : "s"} behind ${gitState.upstream}` });
            tipParts.push(`${gitState.behind} behind`);
          }
        }
        for (const b of badges) {
          const span = document.createElement("span");
          span.className = `hub-sync-pill ${b.cls}`;
          span.textContent = b.text;
          span.title = b.title;
          bSync.appendChild(span);
        }
        bSync.hidden = badges.length === 0;
      }
      bChip.title = tipParts.join(" · ");
    } else if (bSync) {
      bSync.textContent = "";
      bSync.hidden = true;
    }
  }
}

function opToFlag(op, binary) {
  if (binary) return "B";
  if (op === "create" || op === "mkdir") return "A";
  if (op === "delete") return "D";
  if (op === "rename") return "R";
  if (op === "move") return "MV";
  if (op === "copy") return "C";
  return "M";
}

function matchesMcpFilter(c, filter) {
  if (filter === "all") return true;
  const op = c.op || "edit";
  if (filter === "edit") return op === "edit" || !!c.binary;
  if (filter === "create") return op === "create" || op === "mkdir";
  if (filter === "relocate") return op === "rename" || op === "move";
  if (filter === "copy") return op === "copy";
  if (filter === "delete") return op === "delete";
  return op === filter;
}

function getOpActionLabel(file) {
  if (file.binary) return "Binary";
  switch (file.op) {
    case "rename": return "Renamed";
    case "move": return "Moved";
    case "copy": return "Copied";
    case "mkdir": return "Created folder";
    case "create": return "Created";
    case "delete": return "Deleted";
    case "edit": return "Edited";
    default: return file.flag === "R" ? "Renamed" : file.flag === "D" ? "Deleted" : file.flag === "A" ? "Created" : file.flag === "C" ? "Copied" : "Edited";
  }
}

function getOpTitle(file) {
  if (file.binary) return "Binary File Updated";
  switch (file.op) {
    case "rename": return "Item Renamed";
    case "move": return "Item Moved";
    case "copy": return "Item Copied";
    case "mkdir": return "Directory Created";
    case "create": return "File Created";
    case "delete": return "Item Deleted";
    default: return "File Updated";
  }
}

function getOpNote(file) {
  if (file.binary) return "Binary file — text diff is not available.";
  switch (file.op) {
    case "rename": return "Renamed in place without changing its parent directory. No text diff is recorded for rename operations.";
    case "move": return "Moved to a different directory. No text diff is recorded for move operations.";
    case "copy": return "Copied from the source path. The original item remains untouched.";
    case "mkdir": return "Created a new directory (including any missing parent directories).";
    case "delete": return "Removed from the workspace. No text diff snapshot is available for this deletion.";
    default: return "No text diff available for this change.";
  }
}

function isMetaOnlyFile(file) {
  if (!file) return false;
  if (file.binary) return true;
  return file.op === "rename" || file.op === "move" || file.op === "copy" || file.op === "mkdir" || file.op === "delete";
}

function renderMetaSummaryCard(file) {
  const card = document.createElement("div");
  card.className = "changes-meta-card";

  const head = document.createElement("div");
  head.className = "changes-meta-head";
  const headLeft = document.createElement("div");
  headLeft.className = "changes-meta-head-left";
  const flag = document.createElement("span");
  flag.className = `changes-flag flag-${flagClass(file.flag)}`;
  flag.textContent = file.flag || "M";
  const titleWrap = document.createElement("div");
  const title = document.createElement("div");
  title.className = "changes-meta-title";
  title.textContent = getOpTitle(file);
  const sub = document.createElement("div");
  sub.className = "changes-meta-sub";
  sub.textContent = file.binary ? "Binary asset · No text diff" : "Metadata operation · No text diff";
  titleWrap.append(title, sub);
  headLeft.append(flag, titleWrap);
  head.appendChild(headLeft);

  if (file.src) {
    const tag = document.createElement("span");
    tag.className = `changes-src-tag src-${file.src}`;
    tag.textContent = file.src.toUpperCase();
    head.appendChild(tag);
  }

  const body = document.createElement("div");
  body.className = "changes-meta-body";

  const addPathRow = (label, value, extraCls) => {
    const row = document.createElement("div");
    row.className = "changes-meta-row";
    const lbl = document.createElement("span");
    lbl.className = "changes-meta-label";
    lbl.textContent = label;
    const code = document.createElement("code");
    code.className = "changes-meta-path" + (extraCls ? " " + extraCls : "");
    code.textContent = value;
    row.append(lbl, code);
    body.appendChild(row);
  };

  if (file.oldPath) {
    const isCopy = file.op === "copy";
    addPathRow(isCopy ? "Source" : "From", file.oldPath, isCopy ? "" : "is-from");
    addPathRow(isCopy ? "Copied to" : "To", file.path, "is-to");
  } else {
    addPathRow("Path", file.path, file.op === "delete" || file.flag === "D" ? "is-from" : "");
  }

  const infoGrid = document.createElement("div");
  infoGrid.className = "changes-meta-info-grid";
  const addInfo = (k, v) => {
    const cell = document.createElement("div");
    const ke = document.createElement("div");
    ke.className = "changes-meta-k";
    ke.textContent = k;
    const ve = document.createElement("div");
    ve.className = "changes-meta-v";
    ve.textContent = v;
    cell.append(ke, ve);
    infoGrid.appendChild(cell);
  };
  addInfo("Origin", file.src === "webui" ? "Web UI" : file.src === "mcp" ? "MCP Tool" : "Git");
  addInfo("Recorded", file.rawTime ? `${file.rawTime}${file.time ? ` (${file.time})` : ""}` : (file.time || "—"));
  body.appendChild(infoGrid);

  const note = document.createElement("div");
  note.className = "changes-meta-note";
  note.textContent = getOpNote(file);
  body.appendChild(note);

  card.append(head, body);
  return card;
}

function getAllGroups() {
  const groups = [];
  if (gitState.isRepo) {
    groups.push({ id: "working", kind: "working", title: "Working Changes", count: gitState.working.length });
    groups.push({ id: "staged", kind: "staged", title: "Staged Changes", count: gitState.staged.length });
  }
  groups.push({ id: "mcp", kind: "mcp", title: "MCP Session Log", count: mcpChanges.length });
  if (gitState.isRepo) {
    for (const c of gitState.commits) {
      groups.push({ id: "commit:" + c.hash, kind: "commit", title: c.subject || c.shortHash, commit: c });
    }
  }
  return groups;
}

function getSelectedGroup() {
  const all = getAllGroups();
  return all.find((g) => g.id === selectedGroupId) || all[0];
}

function getFilesForGroup(group) {
  if (!group) return [];
  if (group.kind === "working") {
    return gitState.working.map((e) => ({ path: e.path, oldPath: e.oldPath, flag: e.flag || "M", src: "git" }));
  }
  if (group.kind === "staged") {
    return gitState.staged.map((e) => ({ path: e.path, oldPath: e.oldPath, flag: e.flag || "M", src: "git" }));
  }
  if (group.kind === "mcp") {
    return mcpChanges
      .filter((c) => matchesMcpFilter(c, mcpOpFilter))
      .map((c) => ({
        id: c.id,
        path: c.path,
        oldPath: c.oldPath,
        op: c.op || "edit",
        flag: opToFlag(c.op, c.binary),
        src: c.source === "webui" ? "webui" : "mcp",
        added: c.added || 0,
        removed: c.removed || 0,
        time: formatRelTime(c.time),
        rawTime: c.time ? String(c.time).replace("T", " ").replace(/\.\d+Z?$/, "") : "",
        binary: !!c.binary,
        truncated: !!c.truncated,
      }));
  }
  if (group.kind === "commit" && group.commit) {
    const cached = commitFilesCache.get(group.commit.hash);
    if (!cached || !Array.isArray(cached.files)) return [];
    return cached.files.map((f) => ({
      path: f.path,
      oldPath: f.oldPath,
      flag: f.flag || "M",
      src: "git",
      added: f.added || 0,
      removed: f.removed || 0,
      binary: !!f.binary,
    }));
  }
  return [];
}

function updateSourceTabs() {
  const tabs = $("changesSourceTabs");
  if (tabs) tabs.classList.toggle("hidden", activeLens !== "changes");
  const counts = {
    working: gitState.working.length,
    staged: gitState.staged.length,
    mcp: mcpChanges.length,
  };
  if (lastChangesGroup === "staged" && counts.staged === 0) {
    lastChangesGroup = gitState.isRepo ? "working" : "mcp";
    if (selectedGroupId === "staged") selectedGroupId = lastChangesGroup;
  }
  const cW = $("srcCountWorking");
  const cS = $("srcCountStaged");
  const cM = $("srcCountMcp");
  if (cW) cW.textContent = String(counts.working);
  if (cS) cS.textContent = String(counts.staged);
  if (cM) cM.textContent = String(counts.mcp);
  document.querySelectorAll("[data-change-source]").forEach((btn) => {
    const key = btn.dataset.changeSource;
    const hideStaged = key === "staged" && counts.staged === 0;
    btn.classList.toggle("hidden", hideStaged);
    const active = key === lastChangesGroup;
    btn.classList.toggle("is-active", active);
    btn.classList.toggle("is-empty", (counts[key] || 0) === 0 && !active);
    btn.setAttribute("aria-pressed", String(active));
  });
}

function renderRail() {
  const container = $("hubRailScroll");
  if (!container) return;
  container.textContent = "";
  const q = railQuery.trim().toLowerCase();

  const gitTitle = document.createElement("div");
  gitTitle.className = "rail-group-title";
  gitTitle.textContent = "Commits";
  container.appendChild(gitTitle);

  if (!gitState.isRepo) {
    const banner = document.createElement("div");
    banner.className = "rail-non-git";
    banner.textContent = gitState.reason === "no_git"
      ? "Git is not installed on this server. Use the Changes or System Logs tabs."
      : "This workspace is not a Git repository. Use the Changes or System Logs tabs.";
    container.appendChild(banner);
    return;
  }

  const commits = gitState.commits.filter((c) => {
    if (!q) return true;
    return `${c.subject || ""} ${c.shortHash || ""} ${c.author || ""}`.toLowerCase().includes(q);
  });

  if (!commits.length) {
    const empty = document.createElement("div");
    empty.className = "rail-non-git";
    empty.textContent = gitState.commits.length ? "No commits match your search." : "No commits yet.";
    container.appendChild(empty);
    return;
  }

  for (const c of commits) {
    const gid = "commit:" + c.hash;
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "rail-item rail-commit-row"
      + (gid === selectedGroupId ? " is-selected" : "")
      + (c.unpushed ? " is-unpushed" : "");
    const dot = document.createElement("span");
    dot.className = "rail-commit-dot";
    const body = document.createElement("span");
    body.className = "rail-item-body";
    const title = document.createElement("div");
    title.className = "rail-item-title";
    title.textContent = c.subject || c.shortHash;
    title.title = c.subject || c.hash;
    const meta = document.createElement("div");
    meta.className = "rail-item-meta";
    const metaText = document.createElement("span");
    metaText.textContent = [c.shortHash, c.author, c.date || formatRelTime(c.iso)].filter(Boolean).join(" · ");
    meta.appendChild(metaText);
    if (c.unpushed) {
      const badge = document.createElement("span");
      badge.className = "rail-unpushed-pill";
      badge.textContent = "unpushed";
      badge.title = gitState.upstream
        ? `Not yet pushed to ${gitState.upstream}`
        : "Not yet pushed to remote";
      meta.appendChild(badge);
    }
    body.append(title, meta);
    btn.append(dot, body);
    btn.addEventListener("click", () => selectGroup(gid, true));
    container.appendChild(btn);
  }
}

function parseDiffLines(raw) {
  const lines = String(raw || "").split("\n");
  let oldN = 0;
  let newN = 0;
  const out = [];
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (i === lines.length - 1 && line === "") continue;
    if (line.startsWith("diff --git") || line.startsWith("index ") || line.startsWith("--- ") || line.startsWith("+++ ")) {
      continue;
    }
    if (line.startsWith("@@")) {
      const m = line.match(/@@\s+-(\d+)(?:,\d+)?\s+\+(\d+)/);
      if (m) { oldN = parseInt(m[1], 10); newN = parseInt(m[2], 10); }
      out.push({ type: "hunk", text: line });
    } else if (line.startsWith("+")) {
      out.push({ type: "add", oldN: "", newN: newN++, text: line.slice(1) });
    } else if (line.startsWith("-")) {
      out.push({ type: "del", oldN: oldN++, newN: "", text: line.slice(1) });
    } else {
      out.push({ type: "ctx", oldN: oldN++, newN: newN++, text: line.startsWith(" ") ? line.slice(1) : line });
    }
  }
  return out;
}

function renderDiffContent(file, rawDiff, emptyMsg) {
  const diffEl = $("changesDiffView");
  const pathEl = $("hubDiffPath");
  const tagEl = $("hubDiffSrcTag");
  const btnCopy = $("btnChangesCopy");
  const btnOpen = $("btnChangesOpen");
  const diffToggle = $("hubDiffModeToggle");
  if (!diffEl) return;

  const hasDiff = !!rawDiff;
  const copyFallback = file ? (file.oldPath ? `${file.oldPath} -> ${file.path}` : file.path) : "";
  currentDiffText = hasDiff ? rawDiff : copyFallback;
  currentDiffPath = file ? file.path : "";
  currentDiffCanOpen = !!(file && file.flag !== "D" && file.op !== "delete" && file.op !== "mkdir" && file.path);

  if (pathEl) {
    pathEl.textContent = "";
    if (!file) {
      pathEl.textContent = "Select a file to inspect diff";
    } else if (file.oldPath) {
      const oldSpan = document.createElement("span");
      oldSpan.className = "changes-file-old";
      oldSpan.textContent = file.oldPath;
      const arrow = document.createElement("span");
      arrow.className = "changes-file-arrow" + (file.op === "move" ? " is-move" : file.op === "copy" ? " is-copy" : "");
      arrow.textContent = "→";
      const newSpan = document.createElement("span");
      newSpan.textContent = file.path;
      pathEl.append(oldSpan, arrow, newSpan);
      pathEl.title = `${file.oldPath} → ${file.path}`;
    } else {
      pathEl.textContent = file.path;
      pathEl.title = file.path;
    }
  }
  if (tagEl) {
    if (file && file.src) {
      tagEl.hidden = false;
      tagEl.textContent = file.src.toUpperCase();
      tagEl.className = `changes-src-tag src-${file.src}`;
    } else {
      tagEl.hidden = true;
    }
  }
  if (diffToggle) diffToggle.classList.toggle("hidden", !hasDiff);
  if (btnCopy) {
    btnCopy.classList.toggle("hidden", !currentDiffText);
    btnCopy.textContent = hasDiff ? "Copy diff" : "Copy path";
  }
  if (btnOpen) btnOpen.classList.toggle("hidden", !currentDiffCanOpen);

  diffEl.textContent = "";
  if (!rawDiff) {
    if (file && isMetaOnlyFile(file)) {
      diffEl.appendChild(renderMetaSummaryCard(file));
      return;
    }
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = emptyMsg || "No text diff available.";
    diffEl.appendChild(empty);
    return;
  }

  const parsed = parseDiffLines(rawDiff);
  if (!parsed.length) {
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = emptyMsg || "No text diff lines.";
    diffEl.appendChild(empty);
    return;
  }

  const useSplit = diffMode === "split";
  const MAX_DIFF_ROWS = 4000;
  const capped = parsed.length > MAX_DIFF_ROWS;
  const rows = capped ? parsed.slice(0, MAX_DIFF_ROWS) : parsed;
  const table = document.createElement("table");
  table.className = useSplit ? "diff-split-table" : "diff-table";
  const colgroup = document.createElement("colgroup");
  const colWidths = useSplit ? ["42px", "", "42px", ""] : ["42px", "18px", ""];
  for (const w of colWidths) {
    const col = document.createElement("col");
    if (w) col.style.width = w;
    colgroup.appendChild(col);
  }
  table.appendChild(colgroup);
  const tbody = document.createElement("tbody");

  if (!useSplit) {
    for (const l of rows) {
      const tr = document.createElement("tr");
      if (l.type === "hunk") {
        tr.className = "diff-row-hunk";
        const td = document.createElement("td");
        td.colSpan = 3;
        td.textContent = l.text;
        tr.appendChild(td);
      } else {
        tr.className = l.type === "add" ? "diff-row-add" : l.type === "del" ? "diff-row-del" : "";
        const num = document.createElement("td");
        num.className = "diff-num";
        num.textContent = l.newN !== "" ? String(l.newN) : String(l.oldN);
        const sign = document.createElement("td");
        sign.className = "diff-sign";
        sign.textContent = l.type === "add" ? "+" : l.type === "del" ? "−" : " ";
        const code = document.createElement("td");
        code.className = "diff-code";
        code.textContent = l.text || " ";
        tr.append(num, sign, code);
      }
      tbody.appendChild(tr);
    }
  } else {
    for (let i = 0; i < rows.length; i++) {
      const l = rows[i];
      const tr = document.createElement("tr");
      if (l.type === "hunk") {
        tr.className = "diff-row-hunk";
        const td = document.createElement("td");
        td.colSpan = 4;
        td.textContent = l.text;
        tr.appendChild(td);
      } else if (l.type === "ctx") {
        tr.append(
          makeCell("diff-num", String(l.oldN)),
          makeCell("split-cell", l.text || " "),
          makeCell("diff-num", String(l.newN)),
          makeCell("split-cell last", l.text || " "),
        );
      } else if (l.type === "del" && rows[i + 1] && rows[i + 1].type === "add") {
        const r = rows[++i];
        tr.append(
          makeCell("diff-num", String(l.oldN)),
          makeCell("split-cell del", l.text || " "),
          makeCell("diff-num", String(r.newN)),
          makeCell("split-cell add last", r.text || " "),
        );
      } else if (l.type === "del") {
        tr.append(
          makeCell("diff-num", String(l.oldN)),
          makeCell("split-cell del", l.text || " "),
          makeCell("diff-num", ""),
          makeCell("split-cell empty last", ""),
        );
      } else {
        tr.append(
          makeCell("diff-num", ""),
          makeCell("split-cell empty", ""),
          makeCell("diff-num", String(l.newN)),
          makeCell("split-cell add last", l.text || " "),
        );
      }
      tbody.appendChild(tr);
    }
  }
  table.appendChild(tbody);
  diffEl.appendChild(table);
  if (capped) {
    const note = document.createElement("div");
    note.className = "logs-empty";
    note.textContent = `Diff truncated to ${MAX_DIFF_ROWS} of ${parsed.length} lines.`;
    diffEl.appendChild(note);
  }
}

function makeCell(cls, text) {
  const td = document.createElement("td");
  td.className = cls;
  td.textContent = text;
  return td;
}

function renderInspectorHeader(group) {
  const eyebrow = $("hubInspEyebrow");
  const title = $("hubInspTitle");
  const meta = $("hubInspMeta");
  const actions = $("hubInspActions");
  if (!eyebrow || !title || !meta || !actions) return;

  actions.textContent = "";
  meta.textContent = "";
  if (!group) {
    eyebrow.textContent = "—";
    title.textContent = "Nothing selected";
    return;
  }
  if (group.kind === "working") {
    eyebrow.textContent = "UNSTAGED · WORKING TREE";
    title.textContent = "Working Changes";
    meta.textContent = `${gitState.working.length} files changed`;
    const badge = document.createElement("span");
    badge.className = "rail-badge";
    badge.textContent = "Read-only";
    actions.appendChild(badge);
  } else if (group.kind === "staged") {
    eyebrow.textContent = "STAGED · INDEX";
    title.textContent = "Staged Changes";
    meta.textContent = `${gitState.staged.length} files staged`;
    const badge = document.createElement("span");
    badge.className = "rail-badge";
    badge.textContent = "Read-only";
    actions.appendChild(badge);
  } else if (group.kind === "mcp") {
    eyebrow.textContent = "LIVE RING BUFFER · JSONL";
    title.textContent = "MCP Session Log";
    meta.textContent = `${mcpChanges.length} recorded changes`;
    const clearBtn = document.createElement("button");
    clearBtn.type = "button";
    clearBtn.className = "ghost danger";
    clearBtn.textContent = "Clear log";
    clearBtn.addEventListener("click", clearMcpHistory);
    actions.appendChild(clearBtn);
  } else if (group.kind === "commit" && group.commit) {
    const c = group.commit;
    eyebrow.textContent = `COMMIT ${c.shortHash}`;
    title.textContent = c.subject || c.shortHash;
    meta.textContent = [c.author, c.date || formatRelTime(c.iso)].filter(Boolean).join(" · ");
    const copyBtn = document.createElement("button");
    copyBtn.type = "button";
    copyBtn.className = "ghost";
    copyBtn.textContent = "Copy hash";
    copyBtn.addEventListener("click", async () => {
      try {
        await copyToClipboard(c.hash);
        setStatus("commit hash copied");
      } catch (_) {
        setStatus("failed to copy hash", true);
      }
    });
    actions.appendChild(copyBtn);
  }
}

function selectFileRow(listEl, idx) {
  const rows = listEl.querySelectorAll(".changes-file-row");
  rows.forEach((row, i) => row.classList.toggle("is-selected", i === idx));
}

function renderFilesAndLoadDiff(group) {
  diffLoadSeq++;
  const opBox = $("hubMcpOpFilters");
  if (opBox) opBox.classList.toggle("hidden", !group || group.kind !== "mcp");

  const listEl = $("hubFilesList");
  const countEl = $("hubFilesCount");
  const statsEl = $("hubFilesStats");
  if (!listEl) return;

  const files = getFilesForGroup(group);
  if (selectedFileIdx >= files.length) selectedFileIdx = 0;

  if (countEl) {
    const unit = group && group.kind === "mcp" ? "change" : "file";
    countEl.textContent = `${files.length} ${unit}${files.length === 1 ? "" : "s"}`;
  }
  if (statsEl) {
    const addSum = files.reduce((s, f) => s + (f.added || 0), 0);
    const remSum = files.reduce((s, f) => s + (f.removed || 0), 0);
    statsEl.textContent = (addSum || remSum) ? `+${addSum} -${remSum}` : "";
  }

  listEl.textContent = "";
  if (!files.length) {
    let filesMsg = "No changes in this group.";
    let diffMsg = "No changes to display.";
    if (group && group.kind === "commit") {
      const cached = group.commit ? commitFilesCache.get(group.commit.hash) : null;
      if (cached && cached.error) {
        filesMsg = "Failed to load commit files: " + cached.error;
        diffMsg = "Commit files could not be loaded.";
      } else if (cached) {
        filesMsg = "No files in commit.";
        diffMsg = "No files in commit.";
      } else {
        filesMsg = "Loading files…";
        diffMsg = "Loading commit details…";
      }
    }
    const empty = document.createElement("div");
    empty.className = "logs-empty";
    empty.textContent = filesMsg;
    listEl.appendChild(empty);
    renderDiffContent(null, "", diffMsg);
    return;
  }

  files.forEach((f, idx) => {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "changes-file-row" + (idx === selectedFileIdx ? " is-selected" : "");
    const flag = document.createElement("span");
    flag.className = `changes-flag flag-${flagClass(f.flag)}`;
    flag.textContent = f.flag || "M";
    const info = document.createElement("span");
    info.className = "changes-file-info";
    const p = splitFilePath(f.path);
    const name = document.createElement("div");
    name.className = "changes-file-name";
    if (f.oldPath) {
      const oldP = splitFilePath(f.oldPath);
      const oldSpan = document.createElement("span");
      oldSpan.className = "changes-file-old";
      oldSpan.textContent = oldP.name || f.oldPath;
      const arrow = document.createElement("span");
      arrow.className = "changes-file-arrow" + (f.op === "move" ? " is-move" : f.op === "copy" ? " is-copy" : "");
      arrow.textContent = "→";
      const newSpan = document.createElement("span");
      newSpan.textContent = p.name || f.path;
      name.append(oldSpan, arrow, newSpan);
      name.title = `${f.oldPath} → ${f.path}`;
    } else {
      name.textContent = p.name || f.path;
      name.title = f.path;
    }
    const dir = document.createElement("div");
    dir.className = "changes-file-dir";
    const loc = p.dir || "root";
    const prefixParts = group && group.kind === "mcp"
      ? (f.oldPath && f.op === "move" ? [getOpActionLabel(f)] : [getOpActionLabel(f), loc])
      : [p.dir || "."];
    const prefixText = prefixParts.filter(Boolean).join(" · ");
    const locSpan = document.createElement("span");
    locSpan.className = "changes-file-loc";
    locSpan.textContent = prefixText;
    dir.appendChild(locSpan);
    if (f.time) {
      const sep = document.createElement("span");
      sep.className = "changes-file-sep";
      sep.textContent = "·";
      const timeSpan = document.createElement("span");
      timeSpan.className = "changes-file-time";
      timeSpan.textContent = f.time;
      dir.append(sep, timeSpan);
    }
    dir.title = [prefixText, f.time].filter(Boolean).join(" · ");
    info.append(name, dir);
    btn.append(flag, info);

    if (f.added || f.removed) {
      const stats = document.createElement("span");
      stats.className = "changes-file-stats";
      if (f.added) {
        const a = document.createElement("div");
        a.className = "diff-stat-add";
        a.textContent = `+${f.added}`;
        stats.appendChild(a);
      }
      if (f.removed) {
        const r = document.createElement("div");
        r.className = "diff-stat-rem";
        r.textContent = `-${f.removed}`;
        stats.appendChild(r);
      }
      btn.appendChild(stats);
    } else if (group && group.kind === "mcp" && f.src) {
      const mini = document.createElement("span");
      mini.className = `changes-file-src-mini src-${f.src}`;
      mini.textContent = f.src === "webui" ? "UI" : "AI";
      btn.appendChild(mini);
    }

    btn.addEventListener("click", () => {
      selectedFileIdx = idx;
      mobileView = "diff";
      syncMobileView();
      selectFileRow(listEl, idx);
      loadSelectedFileDiff(group, files[idx]);
    });
    listEl.appendChild(btn);
  });

  loadSelectedFileDiff(group, files[selectedFileIdx]);
}

async function loadSelectedFileDiff(group, file) {
  const seq = ++diffLoadSeq;
  if (!group || !file) return;
  if (file.binary) {
    renderDiffContent(file, "", "Binary file — text diff is not available.");
    return;
  }
  try {
    if (group.kind === "mcp") {
      const detail = await api("/changes/" + encodeURIComponent(file.id));
      if (seq !== diffLoadSeq) return;
      renderDiffContent(file, detail.diff || "", detail.truncated ? "Diff truncated." : "No text diff available.");
      if (unreadCount > 0) setUnreadCount(0);
    } else if (group.kind === "working" || group.kind === "staged") {
      const staged = group.kind === "staged" ? "true" : "false";
      const res = await api(`/git/diff?staged=${staged}&path=${encodeURIComponent(file.path)}`);
      if (seq !== diffLoadSeq) return;
      renderDiffContent(file, res.diff || "", res.diff ? "" : "Untracked or empty diff.");
    } else if (group.kind === "commit" && group.commit) {
      const res = await api(`/git/show/${encodeURIComponent(group.commit.hash)}?path=${encodeURIComponent(file.path)}`);
      if (seq !== diffLoadSeq) return;
      renderDiffContent(file, res.diff || "", res.truncated ? "Diff truncated." : "No diff output.");
    }
  } catch (err) {
    if (seq !== diffLoadSeq) return;
    renderDiffContent(file, "", "Failed to load diff: " + err.message);
  }
}

async function ensureCommitFiles(commit) {
  if (!commit) return;
  const cached = commitFilesCache.get(commit.hash);
  if (cached && !cached.error) return;
  if (ensureCommitFiles.pending?.has(commit.hash)) return ensureCommitFiles.pending.get(commit.hash);
  if (!ensureCommitFiles.pending) ensureCommitFiles.pending = new Map();
  const inflight = (async () => {
    try {
      const res = await api(`/git/show/${encodeURIComponent(commit.hash)}`);
      commitFilesCache.set(commit.hash, { commit: res.commit || commit, files: res.files || [], error: "" });
    } catch (err) {
      // Do not keep transient failures pinned in the cache across refreshes.
      commitFilesCache.delete(commit.hash);
      setStatus("git show: " + err.message, true);
    } finally {
      ensureCommitFiles.pending.delete(commit.hash);
    }
  })();
  ensureCommitFiles.pending.set(commit.hash, inflight);
  return inflight;
}

let selectGroupSeq = 0;

async function selectGroup(groupId, fromMobileClick) {
  const seq = ++selectGroupSeq;
  selectedGroupId = groupId;
  if (groupId.startsWith("commit:")) lastCommitId = groupId;
  else {
    lastChangesGroup = groupId;
    if (groupId === "mcp" && unreadCount > 0) setUnreadCount(0);
  }
  selectedFileIdx = 0;
  if (fromMobileClick) {
    mobileView = "files";
    syncMobileView();
  }
  const group = getSelectedGroup();
  updateSourceTabs();
  renderRail();
  renderInspectorHeader(group);
  if (group && group.kind === "commit" && group.commit) {
    await ensureCommitFiles(group.commit);
    if (seq !== selectGroupSeq) return;
  }
  renderFilesAndLoadDiff(getSelectedGroup());
}

function syncMobileView() {
  const wb = $("changesWorkbench");
  if (!wb) return;
  wb.dataset.lens = activeLens === "git" ? "git" : "changes";
  wb.dataset.mobileView = mobileView;
}

function renderAllChanges() {
  updateHeaderContext();
  updateUnreadBadge();
  syncMobileView();
  if (activeLens === "changes") {
    if (!gitState.isRepo && lastChangesGroup !== "mcp") lastChangesGroup = "mcp";
    selectedGroupId = lastChangesGroup;
  } else if (activeLens === "git") {
    const firstCommit = gitState.commits[0];
    if (!lastCommitId && firstCommit) lastCommitId = "commit:" + firstCommit.hash;
    selectedGroupId = lastCommitId || "";
  }
  const group = getSelectedGroup();
  if (group) selectedGroupId = group.id;
  updateSourceTabs();
  renderRail();
  renderInspectorHeader(group);
  if (activeLens === "git" && group && group.kind === "commit" && group.commit) {
    const seq = hubLoadSeq;
    const targetId = group.id;
    ensureCommitFiles(group.commit).then(() => {
      if (seq !== hubLoadSeq || selectedGroupId !== targetId) return;
      renderFilesAndLoadDiff(getSelectedGroup());
    });
  } else {
    renderFilesAndLoadDiff(group);
  }
}

async function clearMcpHistory() {
  const ok = await uiConfirm("Clear all recorded code change history?", { title: "Clear Changes", okLabel: "Clear", danger: true });
  if (!ok) return;
  try {
    await api("/changes", { method: "DELETE" });
    mcpChanges = [];
    selectedFileIdx = 0;
    recentFileBadges.clear();
    setUnreadCount(0);
    renderAllChanges();
    setStatus("change history cleared");
  } catch (err) {
    setStatus("changes: " + err.message, true);
  }
}

export async function loadChanges() {
  const seq = ++hubLoadSeq;
  try {
    const [chgR, statusR, logR] = await Promise.allSettled([
      api("/changes?limit=100"),
      api("/git/status"),
      api("/git/log?limit=50"),
    ]);
    if (seq !== hubLoadSeq) return;
    const failures = [];
    const settle = (r, fallback, label) => {
      if (r.status === "fulfilled") return r.value;
      failures.push(label + ": " + ((r.reason && r.reason.message) || "request failed"));
      return fallback;
    };
    const chgRes = settle(chgR, { changes: [] }, "changes");
    const statusRes = settle(statusR, { isRepo: false, reason: "not_repo" }, "git status");
    const logRes = settle(logR, { isRepo: false, entries: [] }, "git log");
    if (failures.length) setStatus("changes: " + failures.join("; "), true);
    mcpChanges = Array.isArray(chgRes.changes) ? chgRes.changes : [];
    const isRepo = Boolean(statusRes && statusRes.isRepo);
    gitState = {
      isRepo,
      reason: (statusRes && statusRes.reason) || "",
      branch: (statusRes && statusRes.branch) || "",
      upstream: (statusRes && statusRes.upstream) || "",
      ahead: (statusRes && Number(statusRes.ahead)) || 0,
      behind: (statusRes && Number(statusRes.behind)) || 0,
      upstreamGone: Boolean(statusRes && statusRes.upstreamGone),
      detached: Boolean(statusRes && statusRes.detached),
      working: (statusRes && Array.isArray(statusRes.working) ? statusRes.working : []),
      staged: (statusRes && Array.isArray(statusRes.staged) ? statusRes.staged : []),
      commits: isRepo && logRes && Array.isArray(logRes.entries) ? logRes.entries : [],
    };
    // Keep cached commit file lists across SSE refreshes; commits are immutable
    // so re-fetching the selected commit's file list on every refresh is waste.
    if (!getAllGroups().some((g) => g.id === selectedGroupId)) {
      selectedGroupId = isRepo && gitState.working.length > 0 ? "working" : "mcp";
    }
    const cur = getSelectedGroup();
    if (cur && cur.kind === "commit" && cur.commit) {
      await ensureCommitFiles(cur.commit);
      if (seq !== hubLoadSeq) return;
    }
    renderAllChanges();
  } catch (err) {
    if (seq !== hubLoadSeq) return;
    setStatus("changes: " + err.message, true);
  }
}

export function setHubLens(lens) {
  activeLens = lens === "logs" ? "logs" : lens === "git" ? "git" : lens === "handoff" ? "handoff" : "changes";
  const cPane = $("hubLensChanges");
  const lPane = $("hubLensLogs");
  const hPane = $("hubLensHandoff");
  if (cPane) cPane.hidden = activeLens === "logs" || activeLens === "handoff";
  if (lPane) lPane.hidden = activeLens !== "logs";
  if (hPane) hPane.hidden = activeLens !== "handoff";
  const tC = $("hubTabChanges");
  const tG = $("hubTabGit");
  const tL = $("hubTabLogs");
  const tH = $("hubTabHandoff");
  if (tC) { tC.classList.toggle("is-active", activeLens === "changes"); tC.setAttribute("aria-selected", String(activeLens === "changes")); }
  if (tG) { tG.classList.toggle("is-active", activeLens === "git"); tG.setAttribute("aria-selected", String(activeLens === "git")); }
  if (tL) { tL.classList.toggle("is-active", activeLens === "logs"); tL.setAttribute("aria-selected", String(activeLens === "logs")); }
  if (tH) { tH.classList.toggle("is-active", activeLens === "handoff"); tH.setAttribute("aria-selected", String(activeLens === "handoff")); }

  if (activeLens === "logs") {
    if (ctx.openLogsLens) ctx.openLogsLens();
  } else if (activeLens === "handoff") {
    if (ctx.closeLogsStream) ctx.closeLogsStream();
    if (ctx.loadHandoff) ctx.loadHandoff();
  } else {
    if (ctx.closeLogsStream) ctx.closeLogsStream();
    mobileView = activeLens === "git" ? "rail" : "files";
    syncMobileView();
    if (gitState.commits.length || mcpChanges.length) {
      renderAllChanges();
    }
    loadChanges();
  }
}

export async function openHubModal(lens = "changes") {
  const modal = $("activityHistoryModal");
  if (!modal) return;
  if (lens === "changes" && unreadCount > 0) {
    lastChangesGroup = "mcp";
    selectedGroupId = "mcp";
    selectedFileIdx = 0;
  }
  if (!modal.open) modal.showModal();
  setHubLens(lens);
  if (lens === "changes" && unreadCount > 0) {
    setUnreadCount(0);
  }
}

export async function openChangesModal() {
  return openHubModal("changes");
}

export async function jumpToMcpFileDiff(path) {
  if (!path) return;
  lastChangesGroup = "mcp";
  selectedGroupId = "mcp";
  mcpOpFilter = "all";
  const modal = $("activityHistoryModal");
  if (modal && !modal.open) modal.showModal();
  await loadChanges();
  const idx = mcpChanges.findIndex((c) => c.path === path);
  selectedFileIdx = idx >= 0 ? idx : 0;
  setHubLens("changes");
  mobileView = "diff";
  syncMobileView();
}

export function notifyWorkspaceChangeEvent(ev) {
  if (!ev) return;
  const modal = $("activityHistoryModal");
  if (ev.op === "handoff") {
    if (modal && modal.open && activeLens === "handoff" && ctx.loadHandoff) {
      clearTimeout(refreshTimer);
      refreshTimer = setTimeout(() => {
        refreshTimer = null;
        ctx.loadHandoff({ silent: true });
      }, 150);
    }
    return;
  }
  if (ev.op === "git") {
    if (modal && modal.open && (activeLens === "changes" || activeLens === "git")) {
      clearTimeout(refreshTimer);
      refreshTimer = setTimeout(() => {
        refreshTimer = null;
        loadChanges();
      }, 300);
    }
    return;
  }
  if (!ev.path) return;
  if (ev.op === "write") recentFileBadges.set(ev.path, "M");
  else if (ev.op === "delete") recentFileBadges.delete(ev.path);
  else if ((ev.op === "rename" || ev.op === "move") && (ev.from || ev.oldPath)) {
    recentFileBadges.delete(ev.from || ev.oldPath);
    recentFileBadges.set(ev.path, "M");
  } else if (ev.op === "copy") recentFileBadges.set(ev.path, "M");
  if (recentFileBadges.size > 200) {
    const oldest = recentFileBadges.keys().next().value;
    if (oldest !== undefined) recentFileBadges.delete(oldest);
  }

  if (modal && modal.open && (activeLens === "changes" || activeLens === "git")) {
    clearTimeout(refreshTimer);
    refreshTimer = setTimeout(() => {
      refreshTimer = null;
      loadChanges();
    }, 300);
  } else {
    setUnreadCount(unreadCount + 1);
  }
}

export function resetChanges() {
  if (refreshTimer) {
    clearTimeout(refreshTimer);
    refreshTimer = null;
  }
  hubLoadSeq++;
  diffLoadSeq++;
  mcpChanges = [];
  gitState = {
    isRepo: false,
    reason: "",
    branch: "",
    upstream: "",
    ahead: 0,
    behind: 0,
    upstreamGone: false,
    detached: false,
    working: [],
    staged: [],
    commits: [],
  };
  commitFilesCache.clear();
  recentFileBadges.clear();
  lastCommitId = "";
  selectedGroupId = lastChangesGroup || "working";
  selectedFileIdx = 0;
  currentDiffText = "";
  currentDiffPath = "";
  currentDiffCanOpen = false;
  unreadCount = loadUnreadCount();
  updateUnreadBadge();
  const modal = $("activityHistoryModal");
  if (modal && modal.open) loadChanges();
}

export function bindChanges() {
  unreadCount = loadUnreadCount();
  updateUnreadBadge();

  const modal = $("activityHistoryModal");
  const btnOpen = $("btnActivityHistory");
  const btnClose = $("btnCloseHub");
  const btnRefresh = $("btnHubRefresh");
  const btnBackRail = $("btnHubBackToRail");
  const btnBackFiles = $("btnHubBackToFiles");
  const btnCopy = $("btnChangesCopy");
  const btnOpenFile = $("btnChangesOpen");
  const searchInput = $("hubRailSearch");

  if (btnOpen) btnOpen.addEventListener("click", () => openHubModal("changes"));
  if (btnClose && modal) btnClose.addEventListener("click", () => modal.close());
  if (modal) {
    modal.addEventListener("close", () => {
      if (ctx.closeLogsStream) ctx.closeLogsStream();
    });
  }
  if (btnRefresh) {
    btnRefresh.addEventListener("click", () => {
      if (activeLens === "logs") {
        if (ctx.openLogsLens) ctx.openLogsLens();
      } else if (activeLens === "handoff") {
        if (ctx.loadHandoff) ctx.loadHandoff();
      } else {
        loadChanges();
      }
    });
  }
  if (btnBackRail) btnBackRail.addEventListener("click", () => { if (activeLens !== "git") return; mobileView = "rail"; syncMobileView(); });
  if (btnBackFiles) btnBackFiles.addEventListener("click", () => { mobileView = "files"; syncMobileView(); });

  if (btnCopy) {
    btnCopy.addEventListener("click", async () => {
      if (!currentDiffText) return;
      try {
        await copyToClipboard(currentDiffText);
        setStatus("diff copied to clipboard");
      } catch (_) {
        setStatus("failed to copy diff", true);
      }
    });
  }
  if (btnOpenFile) {
    btnOpenFile.addEventListener("click", async () => {
      if (!currentDiffPath) return;
      if (modal && modal.open) modal.close();
      if (ctx.openFile) await ctx.openFile(currentDiffPath);
    });
  }
  if (searchInput) {
    let railSearchTimer = null;
    searchInput.addEventListener("input", (ev) => {
      railQuery = ev.target.value;
      clearTimeout(railSearchTimer);
      railSearchTimer = setTimeout(() => renderRail(), 120);
    });
  }

  document.querySelectorAll("[data-hub-lens]").forEach((btn) => {
    btn.addEventListener("click", () => setHubLens(btn.dataset.hubLens));
  });
  document.querySelectorAll("[data-change-source]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const src = btn.dataset.changeSource || "working";
      lastChangesGroup = src;
      selectGroup(src, false);
    });
  });
  document.querySelectorAll("[data-diff-mode]").forEach((btn) => {
    btn.addEventListener("click", () => {
      diffMode = btn.dataset.diffMode || "unified";
      document.querySelectorAll("[data-diff-mode]").forEach((b) => b.classList.toggle("is-active", b === btn));
      const grp = getSelectedGroup();
      const files = getFilesForGroup(grp);
      loadSelectedFileDiff(grp, files[selectedFileIdx]);
    });
  });
  document.querySelectorAll(".changes-chip").forEach((chip) => {
    chip.addEventListener("click", () => {
      mcpOpFilter = chip.dataset.changeFilter || "all";
      selectedFileIdx = 0;
      document.querySelectorAll(".changes-chip").forEach((c) => c.classList.toggle("is-active", c === chip));
      renderFilesAndLoadDiff(getSelectedGroup());
    });
  });

  // Keyboard shortcuts when the unified modal is open
  document.addEventListener("keydown", (ev) => {
    if (!modal || !modal.open || ev.isComposing) return;
    const tag = (ev.target && ev.target.tagName ? ev.target.tagName : "").toUpperCase();
    if (tag === "INPUT" || tag === "TEXTAREA" || tag === "SELECT" || (ev.target && ev.target.isContentEditable)) return;
    if (ev.ctrlKey || ev.metaKey || ev.altKey) return;
    if (ev.key === "Enter" && (tag === "BUTTON" || tag === "A")) return;
    if (ev.key === "1") { setHubLens("changes"); const t = $("hubTabChanges"); if (t) t.focus({ preventScroll: true }); }
    else if (ev.key === "2") { setHubLens("git"); const t = $("hubTabGit"); if (t) t.focus({ preventScroll: true }); }
    else if (ev.key === "3") { setHubLens("logs"); const t = $("hubTabLogs"); if (t) t.focus({ preventScroll: true }); }
    else if (ev.key === "4") { setHubLens("handoff"); const t = $("hubTabHandoff"); if (t) t.focus({ preventScroll: true }); }
    else if (ev.key === "/") {
      ev.preventDefault();
      const target = activeLens === "logs" ? $("logsSearch") : $("hubRailSearch");
      if (target) target.focus();
    } else if (ev.key === "r") {
      ev.preventDefault();
      const btnRefresh = $("btnHubRefresh");
      if (btnRefresh) btnRefresh.click();
      else loadChanges();
    } else if (ev.key === "u" && activeLens !== "logs") {
      diffMode = diffMode === "unified" ? "split" : "unified";
      document.querySelectorAll("[data-diff-mode]").forEach((b) => b.classList.toggle("is-active", b.dataset.diffMode === diffMode));
      const grp = getSelectedGroup();
      loadSelectedFileDiff(grp, getFilesForGroup(grp)[selectedFileIdx]);
    } else if (ev.key === "c" && activeLens !== "logs" && currentDiffText) {
      if (btnCopy) btnCopy.click();
    } else if ((ev.key === "o" || ev.key === "Enter") && activeLens !== "logs") {
      const btnOpen = $("btnChangesOpen");
      if (btnOpen && !btnOpen.classList.contains("hidden") && !btnOpen.disabled) {
        ev.preventDefault();
        btnOpen.click();
      }
    } else if (ev.key === "p" && activeLens === "logs") {
      const btnPause = $("btnLogsPause");
      if (btnPause) btnPause.click();
    } else if ((ev.key === "j" || ev.key === "k" || ev.key === "ArrowDown" || ev.key === "ArrowUp") && activeLens === "git") {
      ev.preventDefault();
      const q = railQuery.trim().toLowerCase();
      const commits = gitState.commits
        .filter((c) => !q || `${c.subject || ""} ${c.shortHash || ""} ${c.author || ""}`.toLowerCase().includes(q))
        .map((c) => "commit:" + c.hash);
      const idx = commits.indexOf(selectedGroupId);
      const down = ev.key === "j" || ev.key === "ArrowDown";
      const next = down ? Math.min(commits.length - 1, idx + 1) : Math.max(0, idx - 1);
      if (next !== idx && commits[next]) {
        selectGroup(commits[next], false);
        const railSel = modal.querySelector(".rail-commit-row.is-selected");
        if (railSel && typeof railSel.scrollIntoView === "function") {
          railSel.scrollIntoView({ block: "nearest" });
        }
      }
    } else if ((ev.key === "j" || ev.key === "k" || ev.key === "ArrowDown" || ev.key === "ArrowUp") && activeLens === "changes") {
      const grp = getSelectedGroup();
      const files = getFilesForGroup(grp);
      if (!files.length) return;
      ev.preventDefault();
      const down = ev.key === "j" || ev.key === "ArrowDown";
      const nextIdx = down ? Math.min(files.length - 1, selectedFileIdx + 1) : Math.max(0, selectedFileIdx - 1);
      if (nextIdx !== selectedFileIdx) {
        selectedFileIdx = nextIdx;
        const listEl = $("hubFilesList");
        if (listEl) selectFileRow(listEl, nextIdx);
        loadSelectedFileDiff(grp, files[nextIdx]);
        const selectedRow = $("hubFilesList")?.querySelector(".changes-file-row.is-selected");
        if (selectedRow && typeof selectedRow.scrollIntoView === "function") {
          selectedRow.scrollIntoView({ block: "nearest" });
        }
      }
    }
  });
}
