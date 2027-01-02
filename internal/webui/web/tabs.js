// tabs.js — Multi-file editor tab management, UI sync, and external conflict banner.

import {
  $,
  editor,
  lineNumbers,
  externalBanner,
  state,
  onState,
  setStatus,
  countLinesFast,
  ctx,
  iconEl,
  getActiveWorkspace,
} from "./core.js";
import { isMarkdownPath, renderMarkdown, resolveRelativePath } from "./markdown.js";
import { updateHighlight, syncHighlightScroll } from "./highlight.js";
import { isImagePath } from "./editor.js";
import { uiConfirm } from "./dialog.js";

function syncImageView() {
  const imgBox = $("imagePreview");
  const imgEl = $("imagePreviewImg");
  const metaEl = $("imagePreviewMeta");
  const stack = $("editorStack");
  const previewEl = $("mdPreview");
  const toggle = $("mdModeToggle");
  if (!imgBox || !imgEl) return false;

  const isImg = isImagePath(state.currentPath);
  if (!isImg) {
    imgBox.classList.add("hidden");
    imgEl.removeAttribute("src");
    imgEl.removeAttribute("data-path");
    if (metaEl) metaEl.textContent = "";
    return false;
  }

  if (toggle) toggle.classList.add("hidden");
  if (previewEl) previewEl.classList.add("hidden");
  if (stack) stack.classList.add("hidden");
  editor.classList.add("hidden");
  lineNumbers.classList.add("hidden");
  imgBox.classList.remove("hidden");

  const ws = getActiveWorkspace();
  const capturedPath = state.currentPath;
  const key = (ws || "") + ":" + capturedPath;
  const src = "/api/raw?path=" + encodeURIComponent(capturedPath) + (ws ? "&ws=" + encodeURIComponent(ws) : "");
  if (imgEl.getAttribute("data-path") !== key) {
    imgEl.setAttribute("data-path", key);
    imgEl.alt = capturedPath;
    if (metaEl) metaEl.textContent = capturedPath;
    imgEl.onload = () => {
      if (metaEl && state.currentPath === capturedPath) {
        metaEl.textContent = `${capturedPath} · ${imgEl.naturalWidth}×${imgEl.naturalHeight}`;
      }
    };
    imgEl.onerror = () => {
      if (metaEl && state.currentPath === capturedPath) {
        metaEl.textContent = `Failed to load image: ${capturedPath}`;
      }
    };
    imgEl.src = src;
  }
  return true;
}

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
  const previewEl = $("mdPreview");
  if (previewEl && t.preview && !previewEl.classList.contains("hidden")) {
    t.previewScrollTop = previewEl.scrollTop;
  }
}

export function snapshotCurrentTab() {
  syncCurrentTab();
}

export function refreshImagePreviewIfPath(path, bust) {
  if (!path || state.currentPath !== path || !isImagePath(path)) return false;
  const imgEl = $("imagePreviewImg");
  if (!imgEl) return false;
  const ws = getActiveWorkspace();
  const base = "/api/raw?path=" + encodeURIComponent(path) + (ws ? "&ws=" + encodeURIComponent(ws) : "");
  imgEl.src = base + "&v=" + encodeURIComponent(String(bust || Date.now()));
  setStatus("synced image update");
  return true;
}

export function refreshMarkdownAssetsIfPath(path, bust) {
  if (!path) return false;
  const previewEl = $("mdPreview");
  if (!previewEl || previewEl.classList.contains("hidden")) return false;
  const ws = getActiveWorkspace();
  let updated = false;
  previewEl.querySelectorAll("img[data-raw-path]").forEach((img) => {
    if (img.getAttribute("data-raw-path") !== path) return;
    const base = "/api/raw?path=" + encodeURIComponent(path) + (ws ? "&ws=" + encodeURIComponent(ws) : "");
    img.src = base + "&v=" + encodeURIComponent(String(bust || Date.now()));
    updated = true;
  });
  return updated;
}

const HTML_EXT_RE = /\.html?$/i;
export function isHtmlPath(path) {
  return typeof path === "string" && HTML_EXT_RE.test(path);
}

export function rawPreviewUrl(path) {
  const ws = getActiveWorkspace();
  return "/api/raw?path=" + encodeURIComponent(path) + (ws ? "&ws=" + encodeURIComponent(ws) : "") + "&preview=1";
}

export function syncMarkdownView() {
  const toggle = $("mdModeToggle");
  const previewEl = $("mdPreview");
  const btnEdit = $("btnMdEdit");
  const btnPreview = $("btnMdPreview");
  if (!toggle || !previewEl) return;

  const stack = $("editorStack");
  const isMd = isMarkdownPath(state.currentPath);
  const isHtml = isHtmlPath(state.currentPath);
  toggle.classList.toggle("hidden", !isMd && !isHtml);
  if (btnPreview) {
    btnPreview.title = isHtml ? "Open HTML preview in browser" : "Preview Markdown";
    btnPreview.setAttribute("aria-label", btnPreview.title);
  }
  if (!isMd) {
    if (btnEdit) btnEdit.classList.toggle("active", isHtml);
    if (btnPreview) btnPreview.classList.remove("active");
    previewEl.classList.add("hidden");
    if (stack) stack.classList.remove("hidden");
    editor.classList.remove("hidden");
    lineNumbers.classList.remove("hidden");
    return;
  }

  const tab = getTab(state.currentPath);
  const showPreview = !!(tab && tab.preview);
  if (btnEdit) btnEdit.classList.toggle("active", !showPreview);
  if (btnPreview) btnPreview.classList.toggle("active", showPreview);

  if (showPreview) {
    const source = editor.value;
    if (previewEl.dataset.renderedSource !== source || previewEl.dataset.renderedPath !== state.currentPath) {
      previewEl.innerHTML = renderMarkdown(source);
      previewEl.dataset.renderedSource = source;
      previewEl.dataset.renderedPath = state.currentPath;
      const ws = getActiveWorkspace();
      previewEl.querySelectorAll("img[src]").forEach((img) => {
        const rawSrc = img.getAttribute("src") || "";
        if (!rawSrc || /^(?:https?:|data:|\/)/i.test(rawSrc)) return;
        const target = resolveRelativePath(state.currentPath, rawSrc);
        if (!target) return;
        img.setAttribute("data-raw-path", target);
        img.src = "/api/raw?path=" + encodeURIComponent(target) + (ws ? "&ws=" + encodeURIComponent(ws) : "");
      });
    }
    previewEl.classList.remove("hidden");
    if (stack) stack.classList.add("hidden");
    editor.classList.add("hidden");
    lineNumbers.classList.add("hidden");
  } else {
    previewEl.classList.add("hidden");
    if (stack) stack.classList.remove("hidden");
    editor.classList.remove("hidden");
    lineNumbers.classList.remove("hidden");
  }
}

export function setMarkdownPreview(preview) {
  if (!state.currentPath) return;
  if (preview && isHtmlPath(state.currentPath)) {
    window.location.assign(rawPreviewUrl(state.currentPath));
    return;
  }
  if (!isMarkdownPath(state.currentPath)) return;
  const tab = getTab(state.currentPath);
  if (!tab) return;
  tab.preview = !!preview;
  syncMarkdownView();
  if (tab.preview) {
    const previewEl = $("mdPreview");
    if (previewEl) previewEl.scrollTop = tab.previewScrollTop || 0;
  } else {
    editor.focus();
  }
}

export function updateUI() {
  const hasFile = !!state.currentPath;
  const isImg = isImagePath(state.currentPath);
  $("btnSave").disabled = !hasFile || isImg || !state.dirty;
  $("btnRename").disabled = !hasFile;
  $("btnDelete").disabled = !hasFile;
  if (!syncImageView()) {
    syncMarkdownView();
  }
  const actions = document.querySelector(".editor-actions");
  if (actions) actions.classList.toggle("hidden", !hasFile);
  $("tokenEstimate").classList.toggle("hidden", !hasFile || isImg);
  $("cursor").classList.toggle("hidden", !hasFile || isImg);
  editor.disabled = !hasFile || isImg;
  $("currentPath").textContent = state.currentPath || "no file selected";
  const badge = $("saveState");
  const showBadge = hasFile && state.dirty;
  badge.textContent = "unsaved";
  badge.classList.toggle("dirty", state.dirty);
  badge.classList.toggle("hidden", !showBadge);
  document.title = (state.dirty ? "● " : "") + (state.currentPath || "NgodingMCP");
  syncCurrentTab();
  ctx.updateLineNumbers();
  ctx.updateTokenEstimate();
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
      preview: isMarkdownPath(path),
      previewScrollTop: 0,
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
  if (lineNum && isMarkdownPath(tab.path) && tab.preview) {
    tab.preview = false;
  }
  const savedPreviewScroll = tab.previewScrollTop || 0;
  ctx.setActiveNode(tab.path);
  updateUI();
  const previewEl = $("mdPreview");
  if (previewEl && tab.preview) {
    tab.previewScrollTop = savedPreviewScroll;
    previewEl.scrollTop = savedPreviewScroll;
  }
  const maxPos = editor.value.length;
  if (lineNum) {
    ctx.jumpToLine(lineNum);
  } else {
    editor.setSelectionRange(Math.min(tab.selectionStart || 0, maxPos), Math.min(tab.selectionEnd || 0, maxPos));
    editor.scrollTop = tab.scrollTop || 0;
    lineNumbers.scrollTop = tab.scrollTop || 0;
    const preEl = $("editorHighlight");
    if (preEl) syncHighlightScroll(editor, preEl);
    ctx.updateCursor();
    if (!(isMarkdownPath(tab.path) && tab.preview)) editor.focus();
  }
  const codeEl = $("editorHighlightCode");
  if (codeEl) updateHighlight(editor, codeEl, tab.path);
  setStatus(tab.statusText || `${countLinesFast(editor.value)} lines · ${tab.size ?? 0} bytes`);
}

export function resetEditorView(statusMsg) {
  clearExternalConflict();
  ctx.setActiveNode(null);
  editor.value = "";
  const codeEl = $("editorHighlightCode");
  if (codeEl) updateHighlight(editor, codeEl, null);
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
      resetEditorView("ready");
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

export async function closeTab(path) {
  const idx = openTabs.findIndex((t) => t.path === path);
  if (idx < 0) return;
  const target = openTabs[idx];
  const isCurrent = state.currentPath === path;
  const isDirty = isCurrent ? !!state.dirty : !!target.dirty;
  if (isDirty && !(await uiConfirm(`Discard unsaved changes in "${path}"?`, {
    danger: true,
    okLabel: "Discard",
  }))) return;
  const curIdx = openTabs.findIndex((t) => t.path === path);
  if (curIdx < 0) return;
  openTabs.splice(curIdx, 1);
  if (isCurrent) {
    if (openTabs.length > 0) {
      applyTabToEditor(openTabs[Math.min(curIdx, openTabs.length - 1)]);
      return;
    }
    resetEditorView("ready");
  }
  renderTabs();
}

let lastTabsSig = "";

export function renderTabs() {
  const bar = $("tabBar");
  if (!bar) return;
  const sig = openTabs.map((t) => `${t.path}\0${t.dirty ? 1 : 0}\0${t.path === state.currentPath ? 1 : 0}`).join("\n");
  if (sig === lastTabsSig) {
    bar.classList.toggle("hidden", openTabs.length === 0);
    return;
  }
  lastTabsSig = sig;
  bar.classList.toggle("hidden", openTabs.length === 0);
  bar.innerHTML = "";
  const frag = document.createDocumentFragment();
  for (const t of openTabs) {
    const isActive = t.path === state.currentPath;
    const el = document.createElement("div");
    el.className = "tab" + (isActive ? " active" : "") + (t.dirty ? " dirty" : "");
    el.setAttribute("role", "tab");
    el.setAttribute("aria-selected", isActive ? "true" : "false");
    el.tabIndex = isActive ? 0 : -1;
    el.title = t.path;
    const name = document.createElement("span");
    name.className = "tab-label";
    name.textContent = (t.dirty ? "● " : "") + t.path.split("/").pop();
    const close = document.createElement("button");
    close.type = "button";
    close.className = "tab-close-btn";
    close.setAttribute("aria-label", "Close " + t.path.split("/").pop());
    close.title = "Close tab";
    close.appendChild(iconEl("x", "tab-close"));
    close.addEventListener("click", (e) => {
      e.stopPropagation();
      closeTab(t.path);
    });
    el.append(name, close);
    el.addEventListener("keydown", (e) => {
      if (e.target !== el) return;
      if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
        e.preventDefault();
        const idx = openTabs.findIndex((x) => x.path === t.path);
        const nextIdx = (idx + (e.key === "ArrowRight" ? 1 : -1) + openTabs.length) % openTabs.length;
        const target = openTabs[nextIdx];
        if (target && target.path !== state.currentPath) {
          Promise.resolve(ctx.openFile(target.path)).then(() => {
            const active = bar.querySelector('.tab[aria-selected="true"]');
            if (active) active.focus();
          });
        }
      } else if (e.key === "Enter" || e.key === " ") {
        e.preventDefault();
        if (t.path !== state.currentPath) ctx.openFile(t.path);
      }
    });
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
    ctx.updateLineNumbersDebounced();
    ctx.updateTokenEstimate();
  }
}

export function bindTabStateListeners() {
  onState(["currentPath", "dirty"], () => {
    updateUI();
  });

  const btnMdEdit = $("btnMdEdit");
  const btnMdPreview = $("btnMdPreview");
  if (btnMdEdit) btnMdEdit.addEventListener("click", () => setMarkdownPreview(false));
  if (btnMdPreview) btnMdPreview.addEventListener("click", () => setMarkdownPreview(true));

  const previewEl = $("mdPreview");
  if (previewEl) {
    previewEl.addEventListener("click", (e) => {
      const link = e.target.closest("a[href]");
      if (!link) return;
      const rawHref = link.getAttribute("href") || "";
      const resolved = resolveRelativePath(state.currentPath, rawHref);
      if (!resolved) return; // external URL or hash anchor — let browser handle it
      e.preventDefault();
      ctx.openFile(resolved);
    });
  }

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
        : status === "offline"
        ? "Offline"
        : "Connecting live sync…";
  });
}
