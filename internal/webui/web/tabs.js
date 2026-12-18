// tabs.js — Multi-file editor tab management, UI sync, and external conflict banner.

import {
  $,
  editor,
  lineNumbers,
  syntaxBanner,
  externalBanner,
  state,
  onState,
  setStatus,
  countLinesFast,
  ctx,
} from "./core.js";

export const openTabs = [];
let applyingTab = false;

export function getTab(path) {
  return openTabs.find((t) => t.path === path) || null;
}

export function syncCurrentTab() {
  if (applyingTab || !state.currentPath) return;
  const t = getTab(state.currentPath);
  if (!t) return;
  t.dirty = !!state.dirty;
  t.content = editor.value;
  t.scrollTop = editor.scrollTop;
  t.selectionStart = editor.selectionStart;
  t.selectionEnd = editor.selectionEnd;
  t.externalConflict = !!state.externalConflict;
}

export function snapshotCurrentTab() {
  syncCurrentTab();
}

export function updateUI() {
  const hasFile = !!state.currentPath;
  $("btnSave").disabled = !hasFile || !state.dirty;
  $("btnRename").disabled = !hasFile;
  $("btnDelete").disabled = !hasFile;
  $("btnCheckSyntax").disabled = !hasFile;
  const actions = document.querySelector(".editor-actions");
  if (actions) actions.classList.toggle("hidden", !hasFile);
  $("tokenEstimate").classList.toggle("hidden", !hasFile);
  $("cursor").classList.toggle("hidden", !hasFile);
  editor.disabled = !hasFile;
  $("currentPath").textContent = state.currentPath || "no file selected";
  const badge = $("saveState");
  badge.textContent = state.dirty ? "unsaved" : "saved";
  badge.classList.toggle("dirty", state.dirty);
  document.title = (state.dirty ? "● " : "") + (state.currentPath || "NgodingMCP");
  syncCurrentTab();
  ctx.updateLineNumbers();
  ctx.updateTokenEstimateNow();
  renderTabs();
}

export function ensureTab(path, initial = {}) {
  if (!path) return null;
  let t = getTab(path);
  if (!t) {
    t = {
      path,
      content: "",
      savedContent: "",
      dirty: false,
      scrollTop: 0,
      selectionStart: 0,
      selectionEnd: 0,
      externalConflict: false,
      externalConflictMsg: "",
      stale: false,
      statusText: "",
      totalLines: null,
      size: null,
      ...initial,
    };
    openTabs.push(t);
  } else {
    Object.assign(t, initial);
  }
  renderTabs();
  return t;
}

export function applyTabToEditor(tab, lineNum = null) {
  applyingTab = true;
  try {
    state.currentPath = tab.path;
    editor.value = tab.content;
    state.dirty = !!tab.dirty;
    state.externalConflict = !!tab.externalConflict;
  } finally {
    applyingTab = false;
  }
  syntaxBanner.classList.add("hidden");
  syntaxBanner.textContent = "";
  ctx.setActiveNode(tab.path);
  updateUI();
  const maxPos = editor.value.length;
  if (lineNum) {
    ctx.jumpToLine(lineNum);
  } else {
    editor.setSelectionRange(Math.min(tab.selectionStart || 0, maxPos), Math.min(tab.selectionEnd || 0, maxPos));
    editor.scrollTop = tab.scrollTop || 0;
    lineNumbers.scrollTop = tab.scrollTop || 0;
    ctx.updateCursor();
    editor.focus();
  }
  setStatus(tab.statusText || `${countLinesFast(editor.value)} lines · ${tab.size ?? 0} bytes`);
}

export function resetEditorView(statusMsg) {
  clearExternalConflict();
  ctx.setActiveNode(null);
  editor.value = "";
  syntaxBanner.classList.add("hidden");
  syntaxBanner.textContent = "";
  state.currentPath = null;
  state.dirty = false;
  updateUI();
  if (statusMsg) setStatus(statusMsg);
}

export function clearTabs(statusMsg) {
  openTabs.length = 0;
  resetEditorView(statusMsg);
  renderTabs();
}

export function dropTabs(path, isDir = false) {
  const matches = (p) => p === path || (isDir && p.startsWith(path + "/"));
  const wasCurrent = !!state.currentPath && matches(state.currentPath);
  for (let i = openTabs.length - 1; i >= 0; i--) {
    if (matches(openTabs[i].path)) openTabs.splice(i, 1);
  }
  if (wasCurrent) {
    if (openTabs.length > 0) {
      applyTabToEditor(openTabs[0]);
    } else {
      resetEditorView("workspace loaded");
    }
  }
  renderTabs();
}

export function remapTabPaths(from, to) {
  for (const t of openTabs) {
    if (t.path === from) t.path = to;
    else if (t.path.startsWith(from + "/")) t.path = to + t.path.slice(from.length);
  }
  if (state.currentPath === from) state.currentPath = to;
  else if (state.currentPath && state.currentPath.startsWith(from + "/")) {
    state.currentPath = to + state.currentPath.slice(from.length);
  } else {
    renderTabs();
  }
}

export function closeTab(path) {
  const idx = openTabs.findIndex((t) => t.path === path);
  if (idx < 0) return;
  const target = openTabs[idx];
  const isCurrent = state.currentPath === path;
  const isDirty = isCurrent ? !!state.dirty : !!target.dirty;
  if (isDirty && !confirm(`Discard unsaved changes in "${path}"?`)) return;
  openTabs.splice(idx, 1);
  if (isCurrent) {
    if (openTabs.length > 0) {
      applyTabToEditor(openTabs[Math.min(idx, openTabs.length - 1)]);
      return;
    }
    resetEditorView("workspace loaded");
  }
  renderTabs();
}

export function renderTabs() {
  const bar = $("tabBar");
  if (!bar) return;
  bar.classList.toggle("hidden", openTabs.length === 0);
  bar.innerHTML = "";
  const frag = document.createDocumentFragment();
  for (const t of openTabs) {
    const isActive = t.path === state.currentPath;
    const el = document.createElement("div");
    el.className = "tab" + (isActive ? " active" : "") + (t.dirty ? " dirty" : "");
    el.setAttribute("role", "tab");
    el.setAttribute("aria-selected", isActive ? "true" : "false");
    el.title = t.path;
    const name = document.createElement("span");
    name.className = "tab-label";
    name.textContent = (t.dirty ? "● " : "") + t.path.split("/").pop();
    const close = document.createElement("span");
    close.className = "tab-close";
    close.textContent = "✕";
    close.title = "Close tab";
    close.addEventListener("click", (e) => {
      e.stopPropagation();
      closeTab(t.path);
    });
    el.append(name, close);
    el.addEventListener("click", () => {
      if (t.path !== state.currentPath) ctx.openFile(t.path);
    });
    el.addEventListener("auxclick", (e) => {
      if (e.button === 1) {
        e.preventDefault();
        closeTab(t.path);
      }
    });
    frag.appendChild(el);
  }
  bar.appendChild(frag);
}

export function showExternalConflict(msg) {
  const el = $("externalChangeMsg");
  if (el) el.textContent = msg;
  state.externalConflict = true;
}

export function clearExternalConflict() {
  state.externalConflict = false;
}

export function markDirty() {
  if (!state.dirty) {
    state.dirty = true;
  } else {
    ctx.updateLineNumbers();
    ctx.updateTokenEstimate();
  }
}

export function bindTabStateListeners() {
  onState(["currentPath", "dirty"], () => {
    updateUI();
  });

  onState(["externalConflict"], (conflict) => {
    if (!externalBanner) return;
    externalBanner.classList.toggle("hidden", !conflict);
  });

  onState(["sseState"], (status) => {
    const dot = $("liveDot");
    if (!dot) return;
    dot.className = "live-dot" + (status === "connected" ? " connected" : status === "reconnecting" ? " reconnecting" : "");
    dot.title =
      status === "connected"
        ? "Live workspace sync active"
        : status === "reconnecting"
        ? "Reconnecting live sync…"
        : "Connecting live sync…";
  });
}
