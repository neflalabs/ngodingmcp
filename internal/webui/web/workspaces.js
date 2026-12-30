// workspaces.js — Workspace selector, CRUD modal, and workspace switching.

import { $, searchResults, state, api, setStatus, formatBytes, ctx, iconEl, getActiveWorkspace, setActiveWorkspace } from "./core.js";
import { uiConfirm, uiAlert } from "./dialog.js";

export const wsState = {
  data: null,
  busy: false,
  enabled: false,
  tab: "list",
  filter: "",
  searchOpen: false,
  dropOpen: false,
  dropQuery: "",
  dropFocusIdx: -1,
  rootsDraft: [],
  picker: { path: "", parent: "", home: "", dirs: [], loading: false, error: "" },
  collapsedGroups: { saved: false, discovered: true },
};

export function isWorkspaceSettingsOpen() {
  const modal = $("settingsModal");
  const panel = $("settingsWorkspacesPanel");
  return Boolean(modal && modal.open && panel && !panel.hidden);
}

function wsMonogram(name) {
  const s = String(name || "WS").trim();
  const parts = s.split(/[-_\s./]+/).filter(Boolean);
  if (parts.length >= 2) return (parts[0][0] + parts[1][0]).toUpperCase();
  return s.slice(0, 2).toUpperCase() || "WS";
}

function getOrderedDropdownWorkspaces() {
  const d = wsState.data;
  const all = d && Array.isArray(d.workspaces) ? d.workspaces : [];
  const q = wsState.dropQuery.trim().toLowerCase();
  const filtered = all.filter((w) => matchesFilter(w, q));
  const activeSessions = d && Array.isArray(d.activeSessions) ? d.activeSessions : [];
  const liveNames = new Set(activeSessions.map((s) => s.name).filter(Boolean));
  const isPinnedOrLive = (w) => Boolean(w.active || liveNames.has(w.name));
  const pinned = filtered.filter(isPinnedOrLive);
  const others = filtered.filter((w) => !isPinnedOrLive(w));
  return { pinned, others, ordered: [...pinned, ...others], liveNames };
}

export function renderWorkspaceDropdown() {
  const dd = $("wsDropdown");
  const btn = $("btnWorkspaces");
  const listEl = $("wsDropList");
  if (!dd || !btn || !listEl) return;
  dd.classList.toggle("hidden", !wsState.dropOpen);
  btn.setAttribute("aria-expanded", String(wsState.dropOpen));
  if (!wsState.dropOpen) return;

  const { pinned, others, ordered, liveNames } = getOrderedDropdownWorkspaces();
  listEl.innerHTML = "";
  if (!ordered.length) {
    const empty = document.createElement("div");
    empty.className = "sb-dd-empty";
    empty.textContent = "No matching workspaces.";
    listEl.appendChild(empty);
    return;
  }

  let idx = 0;
  const buildRow = (w) => {
    const rowIdx = idx++;
    const row = document.createElement("button");
    row.type = "button";
    row.className = "sb-dd-item" + (w.active ? " active" : "") + (rowIdx === wsState.dropFocusIdx ? " focused" : "");
    row.setAttribute("role", "option");
    row.setAttribute("aria-selected", String(Boolean(w.active)));
    row.disabled = Boolean(w.missing || wsState.busy);
    row.title = w.path || w.name;

    const dot = document.createElement("span");
    const isLive = liveNames.has(w.name);
    dot.className = "dot" + (w.active ? " on" : (w.missing ? " warn" : (isLive ? " live" : (w.discovered ? " auto" : ""))));
    dot.setAttribute("aria-hidden", "true");

    const name = document.createElement("span");
    name.className = "sb-dd-item-name";
    name.textContent = w.name;
    row.append(dot, name);

    if (w.missing) row.append(makeTag("missing", "warn"));
    else if (w.discovered) row.append(makeTag("auto", "discovered"));
    if (w.active) row.append(iconEl("check", "sb-dd-check"));

    row.addEventListener("click", () => {
      closeWorkspaceDropdown();
      if (!w.active) switchWorkspace(w.name);
    });
    return row;
  };

  if (pinned.length) {
    const lbl = document.createElement("div");
    lbl.className = "sb-dd-label";
    lbl.textContent = "Active & Pinned (" + pinned.length + ")";
    listEl.appendChild(lbl);
    for (const w of pinned) listEl.appendChild(buildRow(w));
  }
  if (others.length) {
    const lbl = document.createElement("div");
    lbl.className = "sb-dd-label";
    lbl.textContent = "Others (" + others.length + ")";
    listEl.appendChild(lbl);
    for (const w of others) listEl.appendChild(buildRow(w));
  }
}

export function openWorkspaceDropdown() {
  if (!wsState.enabled) return;
  wsState.dropOpen = true;
  wsState.dropQuery = "";
  wsState.dropFocusIdx = 0;
  const search = $("wsDropSearch");
  if (search) search.value = "";
  renderWorkspaceDropdown();
  if (search) {
    requestAnimationFrame(() => search.focus());
  }
}

export function closeWorkspaceDropdown(restoreFocus = false) {
  if (!wsState.dropOpen) return;
  wsState.dropOpen = false;
  wsState.dropFocusIdx = -1;
  renderWorkspaceDropdown();
  if (restoreFocus && $("btnWorkspaces")) $("btnWorkspaces").focus();
}

export function toggleWorkspaceDropdown() {
  if (wsState.dropOpen) closeWorkspaceDropdown(false);
  else openWorkspaceDropdown();
}

function setWsSearchOpen(open, focusInput) {
  wsState.searchOpen = Boolean(open);
  const toolbar = $("wsToolbar");
  const toggleBtn = $("btnWsSearchToggle");
  const input = $("wsFilter");
  if (toolbar) toolbar.classList.toggle("search-open", wsState.searchOpen);
  if (toggleBtn) toggleBtn.setAttribute("aria-expanded", String(wsState.searchOpen));
  if (wsState.searchOpen && focusInput && input) {
    input.focus();
  }
}

function wsSensitiveLabel(allow) {
  return allow ? "sensitive allowed" : "sensitive blocked";
}

function parseRulesInput(val) {
  return String(val || "")
    .split(/[\n,]+/)
    .map((s) => s.trim())
    .filter(Boolean);
}

function formatRulesInput(arr) {
  return Array.isArray(arr) ? arr.join(", ") : "";
}

function makeTag(text, cls) {
  const t = document.createElement("span");
  t.className = "ws-tag" + (cls ? " " + cls : "");
  t.textContent = text;
  return t;
}

function switchWsTab(tab) {
  wsState.tab = (tab === "form" || tab === "roots" || tab === "stats") ? tab : "list";
  const isList = wsState.tab === "list";
  const isForm = wsState.tab === "form";
  const isRoots = wsState.tab === "roots";
  const isStats = wsState.tab === "stats";
  $("wsTabList").classList.toggle("active", isList);
  $("wsTabList").setAttribute("aria-selected", String(isList));
  $("wsTabList").setAttribute("tabindex", isList ? "0" : "-1");
  $("wsTabForm").classList.toggle("active", isForm);
  $("wsTabForm").setAttribute("aria-selected", String(isForm));
  $("wsTabForm").setAttribute("tabindex", isForm ? "0" : "-1");
  $("wsTabRoots").classList.toggle("active", isRoots);
  $("wsTabRoots").setAttribute("aria-selected", String(isRoots));
  $("wsTabRoots").setAttribute("tabindex", isRoots ? "0" : "-1");
  $("wsTabStats").classList.toggle("active", isStats);
  $("wsTabStats").setAttribute("aria-selected", String(isStats));
  $("wsTabStats").setAttribute("tabindex", isStats ? "0" : "-1");
  $("wsPaneList").classList.toggle("hidden", !isList);
  $("wsPaneForm").classList.toggle("hidden", !isForm);
  $("wsPaneRoots").classList.toggle("hidden", !isRoots);
  $("wsPaneStats").classList.toggle("hidden", !isStats);
  if (isRoots && wsState.data) {
    const roots = Array.isArray(wsState.data.workspaceRoots) ? wsState.data.workspaceRoots : [];
    wsState.rootsDraft = [...roots];
    renderRootsList();
    updateRootsFormState();
    loadPickerDirs(wsState.picker.path || "~");
  }
  if (isStats) {
    const nameEl = $("statsWsName");
    const pathEl = $("statsWsPath");
    if (nameEl) {
      nameEl.textContent = (wsState.data && wsState.data.activeName) || ($("wsName") && $("wsName").textContent) || "unsaved folder";
    }
    if (pathEl) {
      pathEl.textContent = wsState.data && wsState.data.activeRoot ? shortPath(wsState.data.activeRoot) : "";
      pathEl.title = (wsState.data && wsState.data.activeRoot) || "";
    }
    ctx.loadStats();
  }
}

function getCurrentDraftRoots() {
  return wsState.rootsDraft;
}

function countDiscoveredUnderRoot(rootPath) {
  const all = wsState.data && Array.isArray(wsState.data.workspaces) ? wsState.data.workspaces : [];
  const discovered = all.filter((w) => w.discovered && w.path);
  if (!discovered.length) return 0;
  const cleanRoot = String(rootPath || "").replace(/\/+$/, "");
  if (!cleanRoot) return 0;
  if (cleanRoot.startsWith("~/")) {
    const suffix = "/" + cleanRoot.slice(2) + "/";
    return discovered.filter((w) => w.path.includes(suffix)).length;
  }
  const prefix = cleanRoot + "/";
  return discovered.filter((w) => w.path.startsWith(prefix)).length;
}

function normalizeRootForCompare(p) {
  return String(p || "").trim().replace(/\/+$/, "");
}

function isRootSelected(p) {
  const norm = normalizeRootForCompare(p);
  if (!norm) return false;
  return wsState.rootsDraft.some((r) => normalizeRootForCompare(r) === norm);
}

function addRootPath(p) {
  const val = normalizeRootForCompare(p);
  if (!val) return false;
  if (isRootSelected(val)) {
    setStatus("root path already in list");
    return false;
  }
  wsState.rootsDraft.push(val);
  renderRootsList();
  renderPicker();
  updateRootsFormState();
  return true;
}

let pickerLoadSeq = 0;

async function loadPickerDirs(path) {
  const seq = ++pickerLoadSeq;
  wsState.picker.loading = true;
  wsState.picker.error = "";
  renderPicker();
  try {
    const target = path || "~";
    const res = await api("/workspaces/browse?path=" + encodeURIComponent(target));
    if (seq !== pickerLoadSeq) return;
    wsState.picker.path = res.path || "";
    wsState.picker.parent = res.parent || "";
    wsState.picker.home = res.home || "";
    wsState.picker.dirs = Array.isArray(res.dirs) ? res.dirs : [];
  } catch (err) {
    if (seq !== pickerLoadSeq) return;
    wsState.picker.error = err.message || "failed to load folders";
  } finally {
    if (seq === pickerLoadSeq) {
      wsState.picker.loading = false;
      renderPicker();
    }
  }
}

function renderPicker() {
  const pathEl = $("wsPickerPath");
  const upBtn = $("btnWsPickerUp");
  const homeBtn = $("btnWsPickerHome");
  const addCurBtn = $("btnWsPickerAddCurrent");
  const listEl = $("wsPickerList");
  if (!listEl || !pathEl) return;

  const p = wsState.picker;
  pathEl.textContent = p.path || "~";
  pathEl.title = p.path || "";
  if (upBtn) upBtn.disabled = p.loading || !p.parent;
  if (homeBtn) homeBtn.disabled = p.loading || !p.home || p.path === p.home;
  if (addCurBtn) {
    const already = isRootSelected(p.path);
    addCurBtn.disabled = p.loading || !p.path || already;
    addCurBtn.textContent = already ? "Added" : "+ Add this";
  }

  listEl.innerHTML = "";
  if (p.loading) {
    const li = document.createElement("li");
    li.className = "ws-picker-empty";
    li.textContent = "Loading folders…";
    listEl.appendChild(li);
    return;
  }
  if (p.error) {
    const li = document.createElement("li");
    li.className = "ws-picker-empty";
    li.textContent = p.error;
    listEl.appendChild(li);
    return;
  }
  if (!p.dirs.length) {
    const li = document.createElement("li");
    li.className = "ws-picker-empty";
    li.textContent = "No subfolders here.";
    listEl.appendChild(li);
    return;
  }
  for (const dir of p.dirs) {
    const li = document.createElement("li");
    li.className = "ws-picker-item";

    const navBtn = document.createElement("button");
    navBtn.type = "button";
    navBtn.className = "ws-picker-nav";
    navBtn.title = "Open " + dir.path;
    navBtn.append(iconEl("folder", "ws-root-icon"));
    const nameSpan = document.createElement("span");
    nameSpan.className = "ws-picker-name";
    nameSpan.textContent = dir.name;
    navBtn.append(nameSpan);
    navBtn.addEventListener("click", () => loadPickerDirs(dir.path));

    const addBtn = document.createElement("button");
    addBtn.type = "button";
    const selected = isRootSelected(dir.path);
    addBtn.className = selected ? "ghost ws-picker-add added" : "ghost ws-picker-add";
    addBtn.textContent = selected ? "Added" : "+ Add";
    addBtn.disabled = selected;
    addBtn.addEventListener("click", () => addRootPath(dir.path));

    li.append(navBtn, addBtn);
    listEl.appendChild(li);
  }
}

function renderRootsList() {
  const list = $("wsRootsList");
  if (!list) return;
  list.innerHTML = "";
  const savedSet = new Set(
    wsState.data && Array.isArray(wsState.data.workspaceRoots) ? wsState.data.workspaceRoots : []
  );
  if (wsState.rootsDraft.length === 0) {
    const empty = document.createElement("li");
    empty.className = "ws-root-empty";
    empty.textContent = "No discovery roots selected yet — pick a folder below.";
    list.appendChild(empty);
    return;
  }
  wsState.rootsDraft.forEach((rootPath, idx) => {
    const li = document.createElement("li");
    li.className = "ws-root-item";
    const ico = iconEl("folder", "ws-root-icon");
    const pathEl = document.createElement("code");
    pathEl.className = "ws-root-path";
    pathEl.textContent = rootPath;
    pathEl.title = rootPath;

    const meta = document.createElement("span");
    meta.className = "ws-tag ws-root-badge";
    if (!savedSet.has(rootPath)) {
      meta.textContent = "new";
      meta.classList.add("on");
    } else {
      const count = countDiscoveredUnderRoot(rootPath);
      meta.textContent = count > 0 ? count + (count === 1 ? " folder" : " folders") : "saved";
    }

    const del = document.createElement("button");
    del.type = "button";
    del.className = "ghost danger ws-root-remove";
    del.title = "Remove root";
    del.setAttribute("aria-label", "Remove " + rootPath);
    del.appendChild(iconEl("x"));
    del.addEventListener("click", () => {
      wsState.rootsDraft.splice(idx, 1);
      renderRootsList();
      renderPicker();
      updateRootsFormState();
    });

    li.append(ico, pathEl, meta, del);
    list.appendChild(li);
  });
}

function addRootFromInput() {
  const input = $("wsRootsAddInput");
  if (!input) return;
  const val = input.value.trim();
  if (!val) return;
  addRootPath(val);
  input.value = "";
  input.focus();
}

function updateRootsFormState() {
  const clearBtn = $("btnWsRootsClear");
  const saveBtn = $("btnWsRootsSave");
  const summaryEl = $("wsRootsSummary");
  const savedRoots = wsState.data && Array.isArray(wsState.data.workspaceRoots)
    ? wsState.data.workspaceRoots
    : [];
  const currentLines = getCurrentDraftRoots();
  const isDirty = currentLines.join("\n") !== savedRoots.join("\n");
  if (clearBtn) {
    clearBtn.disabled = currentLines.length === 0;
    clearBtn.textContent = currentLines.length === 0 && savedRoots.length > 0 ? "Clear all" : "Clear";
  }
  if (saveBtn) saveBtn.disabled = !isDirty;
  if (summaryEl) {
    const discCount = wsState.data && Array.isArray(wsState.data.workspaces)
      ? wsState.data.workspaces.filter((w) => w.discovered).length
      : 0;
    if (isDirty) {
      summaryEl.textContent = currentLines.length
        ? currentLines.length + (currentLines.length === 1 ? " root path" : " root paths") + " — unsaved changes"
        : "All discovery roots will be cleared on save";
    } else if (savedRoots.length === 0) {
      summaryEl.textContent = "No discovery roots configured yet.";
    } else {
      summaryEl.textContent = savedRoots.length + (savedRoots.length === 1 ? " root active · " : " roots active · ") +
        discCount + (discCount === 1 ? " workspace auto-discovered" : " workspaces auto-discovered");
    }
  }
}

export function renderWorkspaceButton() {
  const d = wsState.data;
  const btn = $("btnWorkspaces");
  const nameEl = $("wsName");
  const avatarEl = $("sbWsAvatar");
  const subEl = $("sbWsSubText");
  const liveDot = $("sbWsLiveDot");
  if (!d) return;
  const label = d.activeName || "unsaved folder";
  if (nameEl) {
    nameEl.textContent = label;
    nameEl.classList.toggle("unsaved", !d.activeName);
  }
  if (avatarEl) avatarEl.textContent = wsMonogram(d.activeName || (d.activeRoot ? d.activeRoot.split("/").filter(Boolean).pop() : "WS"));
  if (subEl) {
    const activeItem = Array.isArray(d.workspaces) ? d.workspaces.find((w) => w.active) : null;
    if (activeItem && activeItem.discovered) subEl.textContent = "auto-discovered";
    else if (activeItem && activeItem.runTier) subEl.textContent = "tier: " + activeItem.runTier;
    else subEl.textContent = wsState.enabled ? "workspace" : "single folder";
  }
  if (liveDot) {
    const hasSessions = Array.isArray(d.activeSessions) && d.activeSessions.some((s) => s.name === d.activeName);
    liveDot.classList.toggle("hidden", !hasSessions);
  }
  if (btn) {
    btn.dataset.single = wsState.enabled ? "false" : "true";
    btn.title = (wsState.enabled ? "Switch workspace (Alt+W / g w)\n" : "Active workspace\n") + d.activeRoot;
  }
  if ($("rootPath")) {
    $("rootPath").textContent = d.activeRoot;
    $("rootPath").title = d.activeRoot;
  }
}

export async function loadWorkspaces() {
  try {
    wsState.data = await api("/workspaces");
  } catch (err) {
    if (err.status === 404 && getActiveWorkspace()) {
      const missing = getActiveWorkspace();
      setActiveWorkspace("");
      wsState.data = await api("/workspaces");
      setStatus(`workspace "${missing}" no longer exists — switched to default`);
    } else {
      throw err;
    }
  }
  renderWorkspaceButton();
  const countEl = $("wsCount");
  if (countEl) {
    const total = Array.isArray(wsState.data?.workspaces) ? wsState.data.workspaces.length : 0;
    countEl.textContent = total ? String(total) : "";
  }
  return wsState.data;
}

function renderActiveSessions(d) {
  const sessWrap = $("wsSessionsWrap");
  const sessList = $("wsSessionsList");
  const sessCount = $("wsSessionsCount");
  if (!sessWrap || !sessList) return;
  const sessions = Array.isArray(d.activeSessions) ? d.activeSessions : [];
  sessList.innerHTML = "";
  if (sessions.length === 0) {
    sessWrap.classList.add("hidden");
    return;
  }
  if (sessCount) {
    sessCount.textContent = sessions.length + " connected";
  }
  for (const s of sessions) {
    const li = document.createElement("li");
    li.className = "ws-session-item";

    const dot = document.createElement("span");
    dot.className = "ws-session-dot";
    dot.setAttribute("aria-hidden", "true");

    const main = document.createElement("div");
    main.className = "ws-session-main";

    const labelEl = document.createElement("span");
    labelEl.className = "ws-session-label";
    labelEl.textContent = s.label || s.shortId || "session";
    main.appendChild(labelEl);

    if (s.label && s.shortId) {
      const idEl = document.createElement("code");
      idEl.className = "ws-session-id";
      idEl.textContent = s.shortId;
      main.appendChild(idEl);
    }

    const target = document.createElement("span");
    target.className = "ws-session-ws";
    target.textContent = s.name || s.root || "(default)";
    target.title = s.root || "";
    main.appendChild(target);

    const timeEl = document.createElement("span");
    timeEl.className = "ws-session-time";
    const dt = s.lastSeen ? new Date(s.lastSeen) : null;
    timeEl.textContent = dt && !isNaN(dt.getTime()) ? dt.toLocaleTimeString() : (s.lastSeen || "");

    li.append(dot, main, timeEl);
    sessList.appendChild(li);
  }
  sessWrap.classList.remove("hidden");
}

// Refresh only the Active Sessions list (used by SSE/polling while the modal
// is open) so live updates do not rebuild the workspace form/list mid-edit.
let activeSessionsSeq = 0;

export async function refreshActiveSessions() {
  if (!isWorkspaceSettingsOpen() || wsState.busy) return;
  const seq = ++activeSessionsSeq;
  try {
    const d = await api("/workspaces");
    if (seq !== activeSessionsSeq) return;
    if (!wsState.data) {
      wsState.data = d;
      renderWorkspaceButton();
    } else {
      wsState.data.activeSessions = d.activeSessions;
      wsState.data.runningProcesses = d.runningProcesses;
    }
    renderActiveSessions(d);
    if (wsState.dropOpen) renderWorkspaceDropdown();
  } catch (_) {
    // Next SSE event or poll tick will retry.
  }
}

let sessionPollTimer = null;

export function stopSessionPolling() {
  if (sessionPollTimer !== null) {
    clearInterval(sessionPollTimer);
    sessionPollTimer = null;
  }
}

export function startSessionPolling() {
  stopSessionPolling();
  // SSE `sessions` events arrive immediately; this poll keeps last-seen
  // timestamps fresh and covers a dropped stream.
  sessionPollTimer = setInterval(() => {
    if (!isWorkspaceSettingsOpen()) {
      stopSessionPolling();
      return;
    }
    refreshActiveSessions();
  }, 4000);
}

function matchesFilter(w, q) {
  if (!q) return true;
  const hay = [
    w.name,
    w.path,
    w.active ? "active" : "",
    w.discovered ? "discovered" : "saved",
    w.missing ? "missing" : "",
    w.runTier || "",
  ]
    .join(" ")
    .toLowerCase();
  return hay.includes(q);
}

function shortPath(p) {
  if (!p) return "";
  const parts = p.split("/").filter(Boolean);
  if (parts.length <= 3) return p;
  return "…/" + parts.slice(-3).join("/");
}

function buildWorkspaceItem(w) {
  const li = document.createElement("li");
  li.className = "ws-item" + (w.active ? " active" : "") + (w.discovered ? " discovered" : "") + (w.missing ? " missing" : "");

  const dot = document.createElement("span");
  dot.className = "ws-dot" + (w.active ? " on" : (w.missing ? " warn" : (w.discovered ? " auto" : "")));
  dot.setAttribute("aria-hidden", "true");

  const main = document.createElement("div");
  main.className = "ws-item-main";

  const nameRow = document.createElement("div");
  nameRow.className = "ws-item-name";
  const title = document.createElement("span");
  title.className = "ws-item-title";
  title.textContent = w.name;
  nameRow.append(title);
  if (w.missing) nameRow.append(makeTag("missing", "warn"));
  if (w.discovered) nameRow.append(makeTag("auto", "discovered"));

  const path = document.createElement("div");
  path.className = "ws-item-path";
  path.textContent = shortPath(w.path);
  path.title = w.path;

  main.append(nameRow, path);

  const badges = [];
  if (w.runTier) badges.push(makeTag("tier: " + w.runTier, "tier"));
  if (w.allowSensitive === true) badges.push(makeTag("sensitive: on", "warn"));
  else if (w.allowSensitive === false) badges.push(makeTag("sensitive: off"));
  if (w.maxFileBytes > 0) badges.push(makeTag("max " + formatBytes(w.maxFileBytes)));
  const ruleCount = (Array.isArray(w.customAllow) ? w.customAllow.length : 0) +
    (Array.isArray(w.customDeny) ? w.customDeny.length : 0);
  if (ruleCount > 0) badges.push(makeTag(ruleCount + (ruleCount === 1 ? " rule" : " rules")));

  if (badges.length > 0) {
    const meta = document.createElement("div");
    meta.className = "ws-item-meta";
    meta.append(...badges);
    main.append(meta);
  }

  const actions = document.createElement("div");
  actions.className = "ws-item-actions";
  if (w.active) {
    const badge = document.createElement("span");
    badge.className = "ws-current-pill";
    badge.textContent = "Current";
    actions.append(badge);
  } else {
    const open = document.createElement("button");
    open.className = "primary ws-btn-open";
    open.textContent = "Open";
    open.disabled = w.missing || wsState.busy;
    open.addEventListener("click", () => switchWorkspace(w.name));
    actions.append(open);
  }

  if (w.discovered) {
    const saveDisc = document.createElement("button");
    saveDisc.className = "ghost";
    saveDisc.textContent = "Save";
    saveDisc.title = "Save this discovered folder to customize its settings";
    saveDisc.addEventListener("click", () => saveDiscoveredWorkspace(w));
    actions.append(saveDisc);
  } else {
    const edit = document.createElement("button");
    edit.className = "ghost";
    edit.textContent = "Edit";
    edit.addEventListener("click", () => editWorkspace(w));
    const del = document.createElement("button");
    del.className = "ghost danger ws-btn-del";
    del.appendChild(iconEl("x"));
    del.title = "Remove from the list (the folder is not touched)";
    del.addEventListener("click", () => deleteWorkspace(w.name));
    actions.append(edit, del);
  }

  li.append(dot, main, actions);
  return li;
}

export function renderWorkspaces() {
  const d = wsState.data;
  if (!d) return;

  const total = Array.isArray(d.workspaces) ? d.workspaces.length : 0;
  const countEl = $("wsCount");
  if (countEl) countEl.textContent = total ? String(total) : "";

  const active = $("wsActive");
  active.innerHTML = "";
  const activeLabel = document.createElement("span");
  activeLabel.className = "ws-active-label";
  activeLabel.textContent = d.activeName || "unsaved folder";
  const code = document.createElement("code");
  code.textContent = shortPath(d.activeRoot);
  code.title = d.activeRoot;
  const eff = document.createElement("span");
  eff.className = "ws-active-eff";
  eff.textContent = wsSensitiveLabel(d.effective.allowSensitive) + " · max " + formatBytes(d.effective.maxFileBytes);
  const statsChip = document.createElement("button");
  statsChip.type = "button";
  statsChip.className = "ws-stats-chip";
  statsChip.textContent = "Stats →";
  statsChip.title = "View statistics for active workspace";
  statsChip.addEventListener("click", () => switchWsTab("stats"));
  active.append(activeLabel, code, eff, statsChip);

  const rootsInfo = $("wsRootsInfo");
  if (rootsInfo) {
    const roots = Array.isArray(d.workspaceRoots) ? d.workspaceRoots : [];
    rootsInfo.classList.remove("hidden");
    if (roots.length > 0) {
      rootsInfo.textContent = "Discovery roots (" + roots.length + "): " + roots.join(", ");
      rootsInfo.title = roots.join("\n") + "\nClick to edit discovery roots";
    } else {
      rootsInfo.textContent = "No discovery roots configured — click to add in Roots";
      rootsInfo.title = "Open Roots tab to configure workspaceRoots";
    }
  }

  const list = $("wsList");
  list.innerHTML = "";
  const q = wsState.filter.trim().toLowerCase();
  const visible = (d.workspaces || []).filter((w) => matchesFilter(w, q));

  const emptyFilter = $("wsEmptyFilter");
  if (emptyFilter) {
    emptyFilter.classList.toggle("hidden", !(total > 0 && visible.length === 0));
  }

  const saved = visible.filter((w) => !w.discovered);
  const discovered = visible.filter((w) => w.discovered);
  const showHeaders = saved.length > 0 && discovered.length > 0;

  if (saved.length > 0) {
    const isCollapsed = showHeaders && !q && wsState.collapsedGroups.saved;
    if (showHeaders) {
      const h = document.createElement("li");
      h.className = "ws-group-label" + (isCollapsed ? " collapsed" : "");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "ws-group-toggle";
      btn.setAttribute("aria-expanded", String(!isCollapsed));
      btn.append(iconEl("chevron", "ws-group-chev"), document.createTextNode("Saved (" + saved.length + ")"));
      btn.addEventListener("click", () => {
        wsState.collapsedGroups.saved = !wsState.collapsedGroups.saved;
        renderWorkspaces();
      });
      h.appendChild(btn);
      list.appendChild(h);
    }
    if (!isCollapsed) {
      for (const w of saved) list.appendChild(buildWorkspaceItem(w));
    }
  }
  if (discovered.length > 0) {
    const isCollapsed = showHeaders && !q && wsState.collapsedGroups.discovered;
    if (showHeaders) {
      const h = document.createElement("li");
      h.className = "ws-group-label" + (isCollapsed ? " collapsed" : "");
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "ws-group-toggle";
      btn.setAttribute("aria-expanded", String(!isCollapsed));
      btn.append(iconEl("chevron", "ws-group-chev"), document.createTextNode("Auto-discovered (" + discovered.length + ")"));
      btn.addEventListener("click", () => {
        wsState.collapsedGroups.discovered = !wsState.collapsedGroups.discovered;
        renderWorkspaces();
      });
      h.appendChild(btn);
      list.appendChild(h);
    }
    if (!isCollapsed) {
      for (const w of discovered) list.appendChild(buildWorkspaceItem(w));
    }
  }

  const warn = $("wsProcWarn");
  if (d.runningProcesses && d.runningProcesses.length) {
    warn.textContent = "Running background processes (" + d.runningProcesses.join(", ") +
      ") belong to the current workspace and keep running in the background.";
    warn.classList.remove("hidden");
  } else {
    warn.classList.add("hidden");
  }

  renderActiveSessions(d);

  $("wsDefaults").textContent = "Defaults: " + wsSensitiveLabel(d.defaults.allowSensitive) +
    ", max " + formatBytes(d.defaults.maxFileBytes) + " per file. Empty settings inherit global defaults.";
}

export function resetWorkspaceForm() {
  $("wsOriginal").value = "";
  $("wsFormTitle").textContent = "Add workspace";
  $("wsFormName").value = "";
  $("wsFormPath").value = "";
  $("wsFormSensitive").value = "";
  $("wsFormMaxMB").value = "";
  $("wsFormRunTier").value = "";
  $("wsFormSensitive").dispatchEvent(new Event("ui:sync"));
  $("wsFormRunTier").dispatchEvent(new Event("ui:sync"));
  $("wsFormCustomAllow").value = "";
  $("wsFormCustomDeny").value = "";
}

function editWorkspace(w) {
  $("wsOriginal").value = w.name;
  $("wsFormTitle").textContent = "Edit “" + w.name + "”";
  $("wsFormName").value = w.name;
  $("wsFormPath").value = w.path;
  $("wsFormSensitive").value = w.allowSensitive === null || w.allowSensitive === undefined
    ? "" : (w.allowSensitive ? "allow" : "block");
  $("wsFormMaxMB").value = w.maxFileBytes > 0 ? String(+(w.maxFileBytes / 1048576).toFixed(2)) : "";
  $("wsFormRunTier").value = w.runTier || "";
  $("wsFormSensitive").dispatchEvent(new Event("ui:sync"));
  $("wsFormRunTier").dispatchEvent(new Event("ui:sync"));
  $("wsFormCustomAllow").value = formatRulesInput(w.customAllow);
  $("wsFormCustomDeny").value = formatRulesInput(w.customDeny);
  switchWsTab("form");
  $("wsFormName").focus();
}

function saveDiscoveredWorkspace(w) {
  resetWorkspaceForm();
  $("wsFormTitle").textContent = "Save “" + w.name + "”";
  $("wsFormName").value = w.name;
  $("wsFormPath").value = w.path;
  switchWsTab("form");
  $("wsFormName").focus();
}

export async function openWorkspacesModal(subtab = "list") {
  closeWorkspaceDropdown(false);
  resetWorkspaceForm();
  wsState.filter = "";
  const filterEl = $("wsFilter");
  if (filterEl) filterEl.value = "";
  setWsSearchOpen(false, false);
  if (ctx.openSettingsTab) {
    await ctx.openSettingsTab("workspaces");
  }
  switchWsTab(subtab);
  startSessionPolling();
  try {
    await loadWorkspaces();
    renderWorkspaces();
  } catch (err) {
    setStatus(err.message, true);
  }
}

async function createWorkspaceFolder() {
  const input = $("wsFormPath");
  const target = input.value.trim();
  if (!target) {
    await uiAlert("Enter an absolute folder path first.", { title: "Create folder" });
    input.focus();
    return;
  }
  try {
    const data = await api("/workspaces/mkdir", { method: "POST", body: { path: target } });
    input.value = data.path || target;
    setStatus("folder ready: " + input.value);
  } catch (err) {
    setStatus(err.message, true);
    await uiAlert(err.message, { title: "Create folder" });
  }
}

export async function saveWorkspace(ev) {
  ev.preventDefault();
  const original = $("wsOriginal").value;
  const sens = $("wsFormSensitive").value;
  const mb = parseFloat($("wsFormMaxMB").value);
  const runTier = $("wsFormRunTier").value;
  const customAllow = parseRulesInput($("wsFormCustomAllow").value);
  const customDeny = parseRulesInput($("wsFormCustomDeny").value);
  const body = {
    name: $("wsFormName").value.trim(),
    path: $("wsFormPath").value.trim(),
    allowSensitive: sens === "" ? null : sens === "allow",
    maxFileBytes: mb > 0 ? Math.round(mb * 1048576) : 0,
    runTier: runTier || "",
    customAllow,
    customDeny,
  };
  if (body.allowSensitive === true && !(await uiConfirm("Allow .env files and private keys in this workspace? The AI will be able to read them.", {
    danger: true,
    okLabel: "Allow",
  }))) {
    return;
  }
  try {
    const path = original ? "/workspaces/" + encodeURIComponent(original) : "/workspaces";
    wsState.data = await api(path, { method: original ? "PUT" : "POST", body });
    renderWorkspaceButton();
    renderWorkspaces();
    resetWorkspaceForm();
    switchWsTab("list");
    setStatus(original ? "workspace updated" : "workspace saved");
  } catch (err) {
    setStatus(err.message, true);
    await uiAlert(err.message, { title: "Workspace" });
  }
}

async function deleteWorkspace(name) {
  if (!(await uiConfirm("Remove “" + name + "” from the list? The folder itself is not deleted.", {
    danger: true,
    okLabel: "Remove",
  }))) return;
  try {
    wsState.data = await api("/workspaces/" + encodeURIComponent(name), { method: "DELETE" });
    renderWorkspaceButton();
    renderWorkspaces();
    if ($("wsOriginal").value === name) resetWorkspaceForm();
    setStatus("workspace removed from the list");
  } catch (err) {
    setStatus(err.message, true);
  }
}

async function switchWorkspace(name) {
  if (wsState.busy) return;
  const dirtyTabs = (ctx.getOpenTabs ? ctx.getOpenTabs() : []).filter((t) => t && t.dirty);
  if (state.dirty || dirtyTabs.length > 0) {
    const names = dirtyTabs.map((t) => t.path).filter(Boolean);
    const message = names.length
      ? "You have unsaved changes in " + names.join(", ") + ". Discard them and switch?"
      : "You have unsaved changes in " + state.currentPath + ". Discard them and switch?";
    if (!(await uiConfirm(message, {
      danger: true,
      okLabel: "Discard",
    }))) return;
  }
  const previousWorkspace = getActiveWorkspace();
  wsState.busy = true;
  renderWorkspaces();
  setStatus("switching to " + name + "…");
  try {
    setActiveWorkspace(name);
    await loadWorkspaces();
    // Clear the old workspace's view state for this tab only after the server
    // accepted the workspace change.
    searchResults.classList.add("hidden");
    searchResults.innerHTML = "";
    $("uploadDir").value = "";
    if (ctx.getProcLogsName()) ctx.closeProcLogs();
    ctx.clearTabs();
    ctx.resetChanges();
    state.expandedDirs.clear();
    state.lastSeq = 0;
    renderWorkspaces();
    ctx.connectWorkspaceEvents();
    await ctx.loadTree();
    if (!$("procPanel").classList.contains("hidden")) await ctx.loadProcesses();
    const actualWorkspace = getActiveWorkspace();
    setStatus(actualWorkspace ? "workspace: " + actualWorkspace : "workspace: default");
    closeWorkspaceDropdown(false);
    if ($("settingsModal") && $("settingsModal").open) $("settingsModal").close();
  } catch (err) {
    setActiveWorkspace(previousWorkspace);
    setStatus(err.message, true);
    await uiAlert(err.message, { title: "Workspace" });
  } finally {
    wsState.busy = false;
    renderWorkspaces();
  }
}

async function saveWorkspaceRoots(ev) {
  ev.preventDefault();
  const lines = getCurrentDraftRoots();
  try {
    wsState.data = await api("/workspaces/roots", {
      method: "PUT",
      body: { workspaceRoots: lines },
    });
    wsState.rootsDraft = [...lines];
    renderWorkspaceButton();
    renderWorkspaces();
    renderRootsList();
    renderPicker();
    updateRootsFormState();
    switchWsTab("list");
    setStatus(lines.length ? "discovery roots saved" : "discovery roots cleared");
  } catch (err) {
    setStatus(err.message, true);
    await uiAlert(err.message, { title: "Discovery roots" });
  }
}

export function bindWorkspaceListeners() {
  if ($("btnWorkspaces")) {
    $("btnWorkspaces").addEventListener("click", (ev) => {
      if (!wsState.enabled) return;
      ev.stopPropagation();
      toggleWorkspaceDropdown();
    });
  }
  if ($("btnWsDropSettings")) {
    $("btnWsDropSettings").addEventListener("click", () => {
      openWorkspacesModal("list");
    });
  }
  if ($("wsDropSearch")) {
    $("wsDropSearch").addEventListener("input", (ev) => {
      wsState.dropQuery = ev.target.value;
      wsState.dropFocusIdx = 0;
      renderWorkspaceDropdown();
    });
    $("wsDropSearch").addEventListener("keydown", (ev) => {
      const { ordered } = getOrderedDropdownWorkspaces();
      if (ev.key === "Escape") {
        ev.preventDefault();
        closeWorkspaceDropdown(true);
      } else if (ev.key === "ArrowDown") {
        ev.preventDefault();
        wsState.dropFocusIdx = Math.min(wsState.dropFocusIdx + 1, ordered.length - 1);
        renderWorkspaceDropdown();
      } else if (ev.key === "ArrowUp") {
        ev.preventDefault();
        wsState.dropFocusIdx = Math.max(wsState.dropFocusIdx - 1, 0);
        renderWorkspaceDropdown();
      } else if (ev.key === "Enter" && ordered[wsState.dropFocusIdx]) {
        ev.preventDefault();
        const target = ordered[wsState.dropFocusIdx];
        closeWorkspaceDropdown(false);
        if (!target.active) switchWorkspace(target.name);
      }
    });
  }
  document.addEventListener("click", (ev) => {
    if (wsState.dropOpen && !ev.target.closest("#sbWsWrap")) {
      closeWorkspaceDropdown(false);
    }
  });
  if ($("settingsModal")) {
    $("settingsModal").addEventListener("close", stopSessionPolling);
  }
  $("wsTabList").addEventListener("click", () => switchWsTab("list"));
  $("wsTabForm").addEventListener("click", () => switchWsTab("form"));
  $("wsTabRoots").addEventListener("click", () => {
    switchWsTab("roots");
  });
  $("wsTabStats").addEventListener("click", () => {
    switchWsTab("stats");
  });
  $("wsRootsInfo").addEventListener("click", () => {
    switchWsTab("roots");
  });
  $("wsRootsForm").addEventListener("submit", saveWorkspaceRoots);
  $("btnWsPickerUp").addEventListener("click", () => {
    if (wsState.picker.parent) loadPickerDirs(wsState.picker.parent);
  });
  $("btnWsPickerHome").addEventListener("click", () => loadPickerDirs(wsState.picker.home || "~"));
  $("btnWsPickerAddCurrent").addEventListener("click", () => {
    if (wsState.picker.path) addRootPath(wsState.picker.path);
  });
  $("btnWsRootsAdd").addEventListener("click", addRootFromInput);
  $("wsRootsAddInput").addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      addRootFromInput();
    }
  });
  $("btnWsRootsClear").addEventListener("click", () => {
    wsState.rootsDraft = [];
    renderRootsList();
    renderPicker();
    updateRootsFormState();
  });
  $("btnWsClearFilter").addEventListener("click", () => {
    wsState.filter = "";
    const filterEl = $("wsFilter");
    if (filterEl) {
      filterEl.value = "";
      filterEl.focus();
    }
    renderWorkspaces();
  });
  $("btnWsSearchToggle").addEventListener("click", () => {
    if (wsState.searchOpen && !wsState.filter.trim()) {
      setWsSearchOpen(false, false);
    } else {
      setWsSearchOpen(true, true);
    }
  });
  $("wsFilter").addEventListener("keydown", (ev) => {
    if (ev.key === "Escape") {
      if (wsState.filter) {
        wsState.filter = "";
        ev.target.value = "";
        renderWorkspaces();
      }
      setWsSearchOpen(false, false);
    }
  });
  $("wsFilter").addEventListener("blur", () => {
    if (!wsState.filter.trim()) {
      setWsSearchOpen(false, false);
    }
  });
  $("btnWsAddNew").addEventListener("click", () => {
    resetWorkspaceForm();
    switchWsTab("form");
    $("wsFormName").focus();
  });
  let wsFilterTimer = null;
  $("wsFilter").addEventListener("input", (ev) => {
    wsState.filter = ev.target.value;
    if (wsFilterTimer) clearTimeout(wsFilterTimer);
    wsFilterTimer = setTimeout(() => {
      wsFilterTimer = null;
      renderWorkspaces();
    }, 120);
  });
  $("wsForm").addEventListener("submit", saveWorkspace);
  $("btnWsCreateFolder").addEventListener("click", createWorkspaceFolder);
  $("btnWsCancelEdit").addEventListener("click", () => {
    resetWorkspaceForm();
    switchWsTab("list");
  });
  $("btnWsUseCurrent").addEventListener("click", () => {
    if (!wsState.data) return;
    $("wsFormPath").value = wsState.data.activeRoot;
    if (!$("wsFormName").value) {
      const parts = wsState.data.activeRoot.split("/").filter(Boolean);
      $("wsFormName").value = parts[parts.length - 1] || "";
    }
  });
}
