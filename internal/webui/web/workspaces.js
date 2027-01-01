// workspaces.js — Workspace selector, CRUD modal, and workspace switching.

import { $, searchResults, state, api, setStatus, formatBytes, ctx, iconEl, getActiveWorkspace, setActiveWorkspace } from "./core.js";
import { uiConfirm, uiAlert } from "./dialog.js";

const WS_COLLAPSE_KEY = "ngodingmcp.wsCollapsedGroups";

function loadCollapsedGroups() {
  try {
    const raw = localStorage.getItem(WS_COLLAPSE_KEY);
    if (raw) {
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === "object") {
        return { saved: false, discovered: true, ...parsed };
      }
    }
  } catch (_) {
    // ignore storage errors
  }
  return { saved: false, discovered: true };
}

function saveCollapsedGroups(map) {
  try {
    localStorage.setItem(WS_COLLAPSE_KEY, JSON.stringify(map));
  } catch (_) {
    // ignore storage errors
  }
}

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
  nameTouched: false,
  manualPathOpen: false,
  formLocked: false,
  collapsedGroups: loadCollapsedGroups(),
};

function createPickerState(mode, defaultScope) {
  return {
    mode,
    scope: defaultScope,
    showHidden: false,
    path: "",
    parent: "",
    home: "",
    homeInScope: true,
    roots: [],
    dirs: [],
    loading: false,
    error: "",
    filter: "",
    creating: false,
    newFolderName: "",
    createBusy: false,
    createError: "",
    seq: 0,
    locked: false,
  };
}

const formPicker = createPickerState("form", "roots");
const rootsPicker = createPickerState("roots", "all");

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
  if (isForm) {
    renderFolderPicker("wsFormPicker", formPicker);
  }
  if (isRoots && wsState.data) {
    const roots = Array.isArray(wsState.data.workspaceRoots) ? wsState.data.workspaceRoots : [];
    wsState.rootsDraft = [...roots];
    renderRootsList();
    updateRootsFormState();
    loadFolderPicker("wsRootsPicker", rootsPicker, rootsPicker.path || "~");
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
  renderFolderPicker("wsRootsPicker", rootsPicker);
  updateRootsFormState();
  return true;
}

function pathBaseName(p) {
  const clean = String(p || "").replace(/\/+$/, "");
  if (!clean || clean === "/") return "/";
  const parts = clean.split("/").filter(Boolean);
  return parts[parts.length - 1] || clean;
}

function isInsideOrEqualPath(parent, target) {
  const p = normalizeRootForCompare(parent);
  const t = normalizeRootForCompare(target);
  if (!p || !t) return false;
  return t === p || t.startsWith(p + "/");
}

function syncFormPathDisplay(val) {
  const clean = String(val || "").trim();
  const display = $("wsFormPathDisplay");
  if (display) {
    display.textContent = clean ? shortPath(clean) : "No folder selected";
    display.title = clean;
    display.classList.toggle("empty", !clean);
  }
}

function setManualPathOpen(open) {
  wsState.manualPathOpen = Boolean(open);
  const wrap = $("wsFormManualWrap");
  const btn = $("btnWsToggleManualPath");
  if (wrap) wrap.classList.toggle("hidden", !wsState.manualPathOpen);
  if (btn) {
    btn.setAttribute("aria-expanded", String(wsState.manualPathOpen));
    btn.textContent = wsState.manualPathOpen ? "Hide manual path" : "Edit path manually";
  }
  if (wsState.manualPathOpen && $("wsFormPath")) $("wsFormPath").focus();
}

function applyPickedFormPath(path, forceAutoName = false) {
  const clean = normalizeRootForCompare(path);
  if (!clean) return;
  const input = $("wsFormPath");
  if (input) input.value = clean;
  syncFormPathDisplay(clean);
  const nameInput = $("wsFormName");
  if (nameInput && (forceAutoName || !wsState.nameTouched || !nameInput.value.trim())) {
    nameInput.value = pathBaseName(clean);
    wsState.nameTouched = false;
  }
  renderFolderPicker("wsFormPicker", formPicker);
}

async function loadFolderPicker(containerId, picker, targetPath) {
  const seq = ++picker.seq;
  picker.loading = true;
  picker.error = "";
  picker.createError = "";
  renderFolderPicker(containerId, picker);
  try {
    const params = new URLSearchParams();
    if (targetPath) params.set("path", targetPath);
    params.set("scope", picker.scope);
    if (picker.showHidden) params.set("hidden", "1");
    params.set("mode", picker.mode);
    const res = await api("/workspaces/browse?" + params.toString());
    if (seq !== picker.seq) return;
    picker.path = res.path || "";
    picker.parent = res.parent || "";
    picker.home = res.home || "";
    picker.homeInScope = res.homeInScope !== false;
    picker.roots = Array.isArray(res.roots) ? res.roots : [];
    picker.dirs = Array.isArray(res.dirs) ? res.dirs : [];
    picker.filter = "";
    picker.creating = false;
    picker.newFolderName = "";
  } catch (err) {
    if (seq !== picker.seq) return;
    picker.error = err.message || "failed to load folders";
  } finally {
    if (seq === picker.seq) {
      picker.loading = false;
      renderFolderPicker(containerId, picker);
    }
  }
}

async function submitNewFolder(containerId, picker) {
  if (picker.createBusy) return;
  const name = String(picker.newFolderName || "").trim();
  if (!name) {
    picker.createError = "Enter a folder name.";
    renderFolderPicker(containerId, picker);
    return;
  }
  picker.createBusy = true;
  picker.createError = "";
  renderFolderPicker(containerId, picker);
  try {
    const data = await api("/workspaces/mkdir", {
      method: "POST",
      body: { parent: picker.path, name, scope: picker.scope },
    });
    const createdPath = data.path || (picker.path.replace(/\/+$/, "") + "/" + name);
    picker.creating = false;
    picker.newFolderName = "";
    picker.createBusy = false;
    setStatus("Folder created: " + pathBaseName(createdPath));
    await loadFolderPicker(containerId, picker, createdPath);
    if (picker.mode === "form" && !picker.locked) {
      applyPickedFormPath(createdPath);
    }
  } catch (err) {
    picker.createBusy = false;
    picker.createError = err.message || "cannot create folder";
    renderFolderPicker(containerId, picker);
  }
}

function buildBreadcrumbSegments(fullPath, roots, scope) {
  const clean = normalizeRootForCompare(fullPath);
  if (!clean) return [];
  const parts = clean.split("/").filter(Boolean);
  const enforce = scope === "roots" && Array.isArray(roots) && roots.length > 0;
  const segs = [{ label: "/", path: "/" }];
  let acc = "";
  for (const part of parts) {
    acc += "/" + part;
    segs.push({ label: part, path: acc });
  }
  return segs.map((s, idx) => ({
    ...s,
    current: idx === segs.length - 1,
    allowed: !enforce || roots.some((r) => isInsideOrEqualPath(r, s.path)),
  }));
}

function renderFolderPicker(containerId, picker) {
  const rootEl = $(containerId);
  if (!rootEl) return;
  rootEl.classList.toggle("locked", Boolean(picker.locked));
  rootEl.innerHTML = "";

  const configuredRoots = Array.isArray(picker.roots) && picker.roots.length
    ? picker.roots
    : (wsState.data && Array.isArray(wsState.data.workspaceRoots) ? wsState.data.workspaceRoots : []);

  // Shortcut chips row (Home when in scope + configured workspaceRoots)
  const showHomeChip = picker.home && picker.homeInScope;
  if (showHomeChip || configuredRoots.length > 0) {
    const shortcuts = document.createElement("div");
    shortcuts.className = "ws-picker-shortcuts";
    if (showHomeChip) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "ws-picker-chip" + (picker.path === picker.home ? " active" : "");
      chip.textContent = "~ Home";
      chip.title = picker.home;
      chip.disabled = picker.loading || picker.locked;
      chip.addEventListener("click", () => loadFolderPicker(containerId, picker, picker.home));
      shortcuts.appendChild(chip);
    }
    for (const r of configuredRoots) {
      const chip = document.createElement("button");
      chip.type = "button";
      chip.className = "ws-picker-chip" + (isInsideOrEqualPath(r, picker.path) ? " active" : "");
      chip.textContent = pathBaseName(r);
      chip.title = r;
      chip.disabled = picker.loading || picker.locked;
      chip.addEventListener("click", () => loadFolderPicker(containerId, picker, r));
      shortcuts.appendChild(chip);
    }
    rootEl.appendChild(shortcuts);
  }

  // Breadcrumb bar + primary action button
  const bar = document.createElement("div");
  bar.className = "ws-picker-bar";

  const upBtn = document.createElement("button");
  upBtn.type = "button";
  upBtn.className = "ghost ws-picker-icon-btn";
  upBtn.textContent = "↑";
  upBtn.title = "Parent folder";
  upBtn.setAttribute("aria-label", "Parent folder");
  upBtn.disabled = picker.loading || picker.locked || !picker.parent;
  upBtn.addEventListener("click", () => {
    if (picker.parent) loadFolderPicker(containerId, picker, picker.parent);
  });

  const crumbs = document.createElement("div");
  crumbs.className = "ws-picker-crumbs";
  const segs = buildBreadcrumbSegments(picker.path, configuredRoots, picker.scope);
  if (!segs.length) {
    const emptyCrumb = document.createElement("span");
    emptyCrumb.className = "ws-picker-crumb current";
    emptyCrumb.textContent = picker.loading ? "Loading…" : "~";
    crumbs.appendChild(emptyCrumb);
  } else {
    segs.forEach((seg, idx) => {
      if (idx > 0 && !(idx === 1 && segs[0].label === "/")) {
        const sep = document.createElement("span");
        sep.className = "ws-picker-sep";
        sep.textContent = "/";
        crumbs.appendChild(sep);
      }
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "ws-picker-crumb" + (seg.current ? " current" : "");
      btn.textContent = seg.label;
      btn.title = seg.path;
      btn.disabled = picker.loading || picker.locked || seg.current || !seg.allowed;
      if (!btn.disabled) {
        btn.addEventListener("click", () => loadFolderPicker(containerId, picker, seg.path));
      }
      crumbs.appendChild(btn);
    });
  }

  const actionBtn = document.createElement("button");
  actionBtn.type = "button";
  actionBtn.className = "primary ws-picker-add-cur";
  if (picker.mode === "roots") {
    const already = isRootSelected(picker.path);
    actionBtn.disabled = picker.loading || picker.locked || !picker.path || already;
    actionBtn.textContent = already ? "Added" : "+ Add this";
    actionBtn.addEventListener("click", () => {
      if (picker.path) addRootPath(picker.path);
    });
  } else {
    const currentSelected = normalizeRootForCompare($("wsFormPath") ? $("wsFormPath").value : "");
    const isSame = Boolean(picker.path && currentSelected === normalizeRootForCompare(picker.path));
    actionBtn.disabled = picker.loading || picker.locked || !picker.path;
    actionBtn.textContent = isSame ? "Selected" : "Use this folder";
    actionBtn.addEventListener("click", () => {
      if (picker.path) applyPickedFormPath(picker.path);
    });
  }

  bar.append(upBtn, crumbs, actionBtn);
  rootEl.appendChild(bar);

  // Tools bar: inline filter, Show hidden, Outside roots (form only), + New folder
  const tools = document.createElement("div");
  tools.className = "ws-picker-tools";

  const filterInput = document.createElement("input");
  filterInput.type = "search";
  filterInput.className = "ws-picker-filter";
  filterInput.placeholder = "Filter folders…";
  filterInput.value = picker.filter;
  filterInput.setAttribute("aria-label", "Filter folders");
  filterInput.disabled = picker.locked;
  filterInput.addEventListener("input", (ev) => {
    picker.filter = ev.target.value;
    renderPickerListItems(listEl, containerId, picker);
  });
  tools.appendChild(filterInput);

  const hiddenBtn = document.createElement("button");
  hiddenBtn.type = "button";
  hiddenBtn.className = "ghost ws-picker-tool-btn" + (picker.showHidden ? " active" : "");
  hiddenBtn.textContent = picker.showHidden ? "Hidden: on" : "Show hidden";
  hiddenBtn.setAttribute("aria-pressed", String(picker.showHidden));
  hiddenBtn.disabled = picker.loading || picker.locked;
  hiddenBtn.addEventListener("click", () => {
    picker.showHidden = !picker.showHidden;
    loadFolderPicker(containerId, picker, picker.path);
  });
  tools.appendChild(hiddenBtn);

  if (picker.mode === "form" && configuredRoots.length > 0) {
    const scopeBtn = document.createElement("button");
    scopeBtn.type = "button";
    const outside = picker.scope === "all";
    scopeBtn.className = "ghost ws-picker-tool-btn" + (outside ? " active" : "");
    scopeBtn.textContent = outside ? "Outside roots: on" : "Outside roots";
    scopeBtn.setAttribute("aria-pressed", String(outside));
    scopeBtn.title = outside ? "Showing all folders (admin)" : "Browse outside configured workspaceRoots";
    scopeBtn.disabled = picker.loading || picker.locked;
    scopeBtn.addEventListener("click", () => {
      picker.scope = outside ? "roots" : "all";
      const nextTarget = picker.scope === "roots" && !configuredRoots.some((r) => isInsideOrEqualPath(r, picker.path))
        ? configuredRoots[0]
        : picker.path;
      loadFolderPicker(containerId, picker, nextTarget);
    });
    tools.appendChild(scopeBtn);
  }

  const newBtn = document.createElement("button");
  newBtn.type = "button";
  newBtn.className = "ghost ws-picker-tool-btn" + (picker.creating ? " active" : "");
  newBtn.textContent = "+ New folder";
  newBtn.disabled = picker.loading || picker.locked || !picker.path;
  newBtn.addEventListener("click", () => {
    picker.creating = !picker.creating;
    picker.newFolderName = "";
    picker.createError = "";
    renderFolderPicker(containerId, picker);
    if (picker.creating) {
      const inp = rootEl.querySelector(".ws-picker-new-input");
      if (inp) inp.focus();
    }
  });
  tools.appendChild(newBtn);
  rootEl.appendChild(tools);

  // Inline new folder row
  if (picker.creating) {
    const newRow = document.createElement("div");
    newRow.className = "ws-picker-new-row";
    const inp = document.createElement("input");
    inp.type = "text";
    inp.className = "ws-picker-new-input";
    inp.placeholder = "New folder name…";
    inp.value = picker.newFolderName;
    inp.disabled = picker.createBusy;
    inp.setAttribute("aria-label", "New folder name");
    inp.addEventListener("input", (ev) => { picker.newFolderName = ev.target.value; });
    inp.addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        submitNewFolder(containerId, picker);
      } else if (ev.key === "Escape") {
        ev.preventDefault();
        picker.creating = false;
        picker.newFolderName = "";
        picker.createError = "";
        renderFolderPicker(containerId, picker);
      }
    });
    const ok = document.createElement("button");
    ok.type = "button";
    ok.className = "primary ws-picker-tool-btn";
    ok.textContent = picker.createBusy ? "Creating…" : "Create";
    ok.disabled = picker.createBusy;
    ok.addEventListener("click", () => submitNewFolder(containerId, picker));
    const cancel = document.createElement("button");
    cancel.type = "button";
    cancel.className = "ghost ws-picker-tool-btn";
    cancel.textContent = "Cancel";
    cancel.disabled = picker.createBusy;
    cancel.addEventListener("click", () => {
      picker.creating = false;
      picker.newFolderName = "";
      picker.createError = "";
      renderFolderPicker(containerId, picker);
    });
    newRow.append(inp, ok, cancel);
    rootEl.appendChild(newRow);
    if (picker.createError) {
      const errEl = document.createElement("div");
      errEl.className = "ws-picker-new-err";
      errEl.textContent = picker.createError;
      rootEl.appendChild(errEl);
    }
  }

  const listEl = document.createElement("ul");
  listEl.className = "ws-picker-list";
  renderPickerListItems(listEl, containerId, picker);
  rootEl.appendChild(listEl);

  requestAnimationFrame(() => {
    crumbs.scrollLeft = crumbs.scrollWidth;
  });
}

function renderPickerListItems(listEl, containerId, picker) {
  listEl.innerHTML = "";
  if (picker.loading) {
    const li = document.createElement("li");
    li.className = "ws-picker-empty";
    li.textContent = "Loading folders…";
    listEl.appendChild(li);
    return;
  }
  if (picker.error) {
    const li = document.createElement("li");
    li.className = "ws-picker-empty";
    li.textContent = picker.error;
    listEl.appendChild(li);
    return;
  }
  const q = String(picker.filter || "").trim().toLowerCase();
  const visible = q ? picker.dirs.filter((d) => d.name.toLowerCase().includes(q)) : picker.dirs;
  if (!visible.length) {
    const li = document.createElement("li");
    li.className = "ws-picker-empty";
    li.textContent = q ? "No matching folders." : "No subfolders here.";
    listEl.appendChild(li);
    return;
  }
  for (const dir of visible) {
    const li = document.createElement("li");
    li.className = "ws-picker-item";

    const navBtn = document.createElement("button");
    navBtn.type = "button";
    navBtn.className = "ws-picker-nav";
    navBtn.title = "Open " + dir.path;
    navBtn.disabled = picker.locked;
    navBtn.append(iconEl("folder", "ws-root-icon"));
    const nameSpan = document.createElement("span");
    nameSpan.className = "ws-picker-name";
    nameSpan.textContent = dir.name;
    navBtn.append(nameSpan);
    navBtn.addEventListener("click", () => loadFolderPicker(containerId, picker, dir.path));

    const badges = document.createElement("span");
    badges.className = "ws-picker-badges";
    if (dir.registered === "saved") badges.appendChild(makeTag("saved", "on"));
    else if (dir.registered === "discovered") badges.appendChild(makeTag("auto", "discovered"));
    if (Array.isArray(dir.markers)) {
      for (const m of dir.markers) badges.appendChild(makeTag(m));
    }

    li.append(navBtn);
    if (badges.childNodes.length > 0) li.append(badges);

    if (picker.mode === "roots") {
      const addBtn = document.createElement("button");
      addBtn.type = "button";
      const selected = isRootSelected(dir.path);
      addBtn.className = selected ? "ghost ws-picker-add added" : "ghost ws-picker-add";
      addBtn.textContent = selected ? "Added" : "+ Add";
      addBtn.disabled = selected || picker.locked;
      addBtn.addEventListener("click", () => addRootPath(dir.path));
      li.append(addBtn);
    }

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
    empty.textContent = "No discovery roots.";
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
      renderFolderPicker("wsRootsPicker", rootsPicker);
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
        ? currentLines.length + (currentLines.length === 1 ? " root" : " roots") + " (unsaved)"
        : "All discovery roots will be cleared on save";
    } else if (savedRoots.length === 0) {
      summaryEl.textContent = "No discovery roots.";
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
      setStatus(`"${missing}" missing — switched to default`);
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
    saveDisc.title = "Save workspace";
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
    del.title = "Remove workspace (keeps folder)";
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
  statsChip.title = "Workspace stats";
  statsChip.addEventListener("click", () => switchWsTab("stats"));
  active.append(activeLabel, code, eff, statsChip);

  const rootsInfo = $("wsRootsInfo");
  if (rootsInfo) {
    const roots = Array.isArray(d.workspaceRoots) ? d.workspaceRoots : [];
    rootsInfo.classList.remove("hidden");
    if (roots.length > 0) {
      rootsInfo.textContent = "Discovery roots (" + roots.length + "): " + roots.join(", ");
      rootsInfo.title = roots.join("\n");
    } else {
      rootsInfo.textContent = "No discovery roots";
      rootsInfo.title = "Configure discovery roots";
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
        saveCollapsedGroups(wsState.collapsedGroups);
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
    const roots = Array.isArray(d.workspaceRoots) ? d.workspaceRoots : [];
    const grouped = new Map();
    for (const w of discovered) {
      const matchedRoot = roots.find((r) => isInsideOrEqualPath(r, w.path)) || "";
      const key = matchedRoot ? pathBaseName(matchedRoot) : "other";
      if (!grouped.has(key)) grouped.set(key, []);
      grouped.get(key).push(w);
    }
    if (grouped.size > 1) {
      for (const [groupName, items] of grouped.entries()) {
        const gKey = "disc:" + groupName;
        const isCollapsed = !q && Boolean(wsState.collapsedGroups[gKey]);
        const h = document.createElement("li");
        h.className = "ws-group-label" + (isCollapsed ? " collapsed" : "");
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "ws-group-toggle";
        btn.setAttribute("aria-expanded", String(!isCollapsed));
        btn.append(iconEl("chevron", "ws-group-chev"), document.createTextNode("Auto-discovered · " + groupName + " (" + items.length + ")"));
        btn.addEventListener("click", () => {
          wsState.collapsedGroups[gKey] = !wsState.collapsedGroups[gKey];
          saveCollapsedGroups(wsState.collapsedGroups);
          renderWorkspaces();
        });
        h.appendChild(btn);
        list.appendChild(h);
        if (!isCollapsed) {
          for (const w of items) list.appendChild(buildWorkspaceItem(w));
        }
      }
    } else {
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
          saveCollapsedGroups(wsState.collapsedGroups);
          renderWorkspaces();
        });
        h.appendChild(btn);
        list.appendChild(h);
      }
      if (!isCollapsed) {
        for (const w of discovered) list.appendChild(buildWorkspaceItem(w));
      }
    }
  }

  const warn = $("wsProcWarn");
  if (d.runningProcesses && d.runningProcesses.length) {
    warn.textContent = "Running in current workspace: " + d.runningProcesses.join(", ") + " (keeps running).";
    warn.classList.remove("hidden");
  } else {
    warn.classList.add("hidden");
  }

  renderActiveSessions(d);

  $("wsDefaults").textContent = "Defaults: " + wsSensitiveLabel(d.defaults.allowSensitive) +
    ", max " + formatBytes(d.defaults.maxFileBytes) + "/file. Blank inherits.";
}

function setFormPathLocked(locked) {
  wsState.formLocked = Boolean(locked);
  formPicker.locked = wsState.formLocked;
  const note = $("wsFormLockNote");
  const manualBtn = $("btnWsToggleManualPath");
  const pathInput = $("wsFormPath");
  const useCurBtn = $("btnWsUseCurrent");
  if (note) note.classList.toggle("hidden", !wsState.formLocked);
  if (manualBtn) manualBtn.disabled = wsState.formLocked;
  if (pathInput) pathInput.disabled = wsState.formLocked;
  if (useCurBtn) useCurBtn.disabled = wsState.formLocked;
  if (wsState.formLocked) setManualPathOpen(false);
}

function isWorkspaceFolderLocked(w) {
  if (!w) return false;
  if (w.active) return true;
  const sessions = wsState.data && Array.isArray(wsState.data.activeSessions) ? wsState.data.activeSessions : [];
  return sessions.some((s) => s.name === w.name || (s.root && w.path && s.root === w.path));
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
  wsState.nameTouched = false;
  setManualPathOpen(false);
  setFormPathLocked(false);
  syncFormPathDisplay("");
  formPicker.scope = "roots";
  formPicker.creating = false;
  formPicker.newFolderName = "";
  formPicker.createError = "";
  renderFolderPicker("wsFormPicker", formPicker);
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
  wsState.nameTouched = true;
  setManualPathOpen(false);
  setFormPathLocked(isWorkspaceFolderLocked(w));
  syncFormPathDisplay(w.path);
  const roots = wsState.data && Array.isArray(wsState.data.workspaceRoots) ? wsState.data.workspaceRoots : [];
  formPicker.scope = roots.length && !roots.some((r) => isInsideOrEqualPath(r, w.path)) ? "all" : "roots";
  switchWsTab("form");
  if (!wsState.formLocked) {
    loadFolderPicker("wsFormPicker", formPicker, w.path || "");
  }
  $("wsFormName").focus();
}

function saveDiscoveredWorkspace(w) {
  resetWorkspaceForm();
  $("wsFormTitle").textContent = "Save “" + w.name + "”";
  $("wsFormName").value = w.name;
  $("wsFormPath").value = w.path;
  wsState.nameTouched = true;
  syncFormPathDisplay(w.path);
  switchWsTab("form");
  loadFolderPicker("wsFormPicker", formPicker, w.path || "");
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
    if (subtab === "form") {
      loadFolderPicker("wsFormPicker", formPicker, "");
    }
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function saveWorkspace(ev) {
  ev.preventDefault();
  const original = $("wsOriginal").value;
  const folderPath = $("wsFormPath").value.trim();
  if (!folderPath) {
    await uiAlert("Select a folder from the picker first (or edit the path manually).", { title: "Workspace" });
    return;
  }
  const sens = $("wsFormSensitive").value;
  const mb = parseFloat($("wsFormMaxMB").value);
  const runTier = $("wsFormRunTier").value;
  const customAllow = parseRulesInput($("wsFormCustomAllow").value);
  const customDeny = parseRulesInput($("wsFormCustomDeny").value);
  const body = {
    name: $("wsFormName").value.trim(),
    path: folderPath,
    allowSensitive: sens === "" ? null : sens === "allow",
    maxFileBytes: mb > 0 ? Math.round(mb * 1048576) : 0,
    runTier: runTier || "",
    customAllow,
    customDeny,
  };
  if (body.allowSensitive === true && !(await uiConfirm("Allow access to .env files and private keys?", {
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
  if (!(await uiConfirm("Remove “" + name + "”? Folder stays on disk.", {
    danger: true,
    okLabel: "Remove",
  }))) return;
  try {
    wsState.data = await api("/workspaces/" + encodeURIComponent(name), { method: "DELETE" });
    renderWorkspaceButton();
    renderWorkspaces();
    if ($("wsOriginal").value === name) resetWorkspaceForm();
    setStatus("workspace removed");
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
      ? "Discard unsaved changes in " + names.join(", ") + "?"
      : "Discard unsaved changes in " + state.currentPath + "?";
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
    renderFolderPicker("wsRootsPicker", rootsPicker);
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
  $("wsTabForm").addEventListener("click", () => {
    switchWsTab("form");
    if (!wsState.formLocked && !formPicker.path && !formPicker.loading) {
      loadFolderPicker("wsFormPicker", formPicker, "");
    }
  });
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
    renderFolderPicker("wsRootsPicker", rootsPicker);
    updateRootsFormState();
  });
  $("btnWsToggleManualPath").addEventListener("click", () => {
    setManualPathOpen(!wsState.manualPathOpen);
  });
  $("wsFormPath").addEventListener("input", (ev) => {
    syncFormPathDisplay(ev.target.value);
  });
  $("wsFormName").addEventListener("input", () => {
    wsState.nameTouched = true;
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
    loadFolderPicker("wsFormPicker", formPicker, "");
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
  $("btnWsCancelEdit").addEventListener("click", () => {
    resetWorkspaceForm();
    switchWsTab("list");
  });
  $("btnWsUseCurrent").addEventListener("click", () => {
    if (!wsState.data || wsState.formLocked) return;
    applyPickedFormPath(wsState.data.activeRoot);
  });
}
