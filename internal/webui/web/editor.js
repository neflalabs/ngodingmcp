// editor.js — Core code editor operations: line numbers, token estimate,
// open/save/syntax check, cursor tracking, indentation, and key bindings.

import {
  $,
  editor,
  lineNumbers,
  syntaxBanner,
  debounce,
  state,
  api,
  setStatus,
  countLinesFast,
  isMobileViewport,
  setSidebarCollapsed,
  ctx,
} from "./core.js";
import { isMarkdownPath } from "./markdown.js";
import { updateHighlight, syncHighlightScroll } from "./highlight.js";

const IMAGE_EXT_RE = /\.(png|jpe?g|gif|webp|svg|ico|bmp|avif)$/i;
export function isImagePath(path) {
  return !!path && IMAGE_EXT_RE.test(path);
}

function refreshHighlight() {
  const codeEl = $("editorHighlightCode");
  if (codeEl) updateHighlight(editor, codeEl, state.currentPath);
}

function syncEditorScroll() {
  lineNumbers.scrollTop = editor.scrollTop;
  const preEl = $("editorHighlight");
  if (preEl) syncHighlightScroll(editor, preEl);
}

const textEncoder = new TextEncoder();

// Setiap buka file Markdown oleh pengguna memulai mode Preview. Reload
// internal (force/preserveScroll) tidak mengubah mode yang sedang dipakai.
function defaultMarkdownMode(tab, lineNum, userInitiated) {
  if (!tab || !userInitiated || lineNum || !isMarkdownPath(tab.path)) return;
  tab.preview = true;
  tab.previewScrollTop = 0;
}

export function updateLineNumbers(force = false) {
  const lines = countLinesFast(editor.value);
  if (!force && lines === state.lastLineCount) return;
  state.lastLineCount = lines;
  const arr = new Array(lines);
  for (let i = 0; i < lines; i++) {
    arr[i] = i + 1;
  }
  lineNumbers.textContent = arr.join("\n") + "\n";
}

export function updateTokenEstimateNow() {
  const bytes = textEncoder.encode(editor.value).length;
  const tokens = Math.floor(bytes / 4);
  $("tokenEstimate").textContent = `~${tokens.toLocaleString()} tokens (${bytes.toLocaleString()} B)`;
}

export const updateTokenEstimate = debounce(updateTokenEstimateNow, 150);

export function jumpToLine(lineNum) {
  const target = Math.max(1, Number(lineNum) || 1);
  const lines = editor.value.split("\n");
  const clamped = Math.min(target, lines.length);
  let start = 0;
  for (let i = 0; i < clamped - 1; i++) {
    start += lines[i].length + 1;
  }
  const end = start + lines[clamped - 1].length;
  editor.focus();
  editor.setSelectionRange(start, end);
  updateCursor();

  const lineHeight = parseFloat(getComputedStyle(editor).lineHeight) || 20;
  const targetTop = Math.max(0, (clamped - 1) * lineHeight - editor.clientHeight / 3);
  editor.scrollTop = targetTop;
  syncEditorScroll();
}

let openFileSeq = 0;

export async function openFile(path, lineNum = null, options = {}) {
  const { force = false, preserveScroll = false } = options;
  const seq = ++openFileSeq;
  if (!force && state.currentPath === path) {
    const current = ctx.getTab(path);
    if (lineNum) {
      if (current && current.preview) {
        current.preview = false;
        ctx.updateUI();
      }
      jumpToLine(lineNum);
    } else {
      if (current && isMarkdownPath(path) && !current.preview) {
        current.preview = true;
        current.previewScrollTop = 0;
        ctx.updateUI();
      } else {
        editor.focus();
      }
    }
    return;
  }
  ctx.snapshotCurrentTab();

  const userInitiated = !force && !preserveScroll;
  const existing = ctx.getTab(path);
  if (userInitiated && existing && !existing.stale) {
    existing.stale = false;
    defaultMarkdownMode(existing, lineNum, userInitiated);
    ctx.applyTabToEditor(existing, lineNum);
    if (isMobileViewport()) {
      setSidebarCollapsed(true, false);
    }
    return;
  }

  const prevScrollTop = editor.scrollTop;
  const previewEl = $("mdPreview");
  const prevPreviewScrollTop = previewEl ? previewEl.scrollTop : 0;
  const prevSelStart = editor.selectionStart;
  const prevSelEnd = editor.selectionEnd;
  try {
    if (isImagePath(path)) {
      const tab = ctx.ensureTab(path, {
        content: "",
        savedContent: "",
        dirty: false,
        externalConflict: false,
        externalConflictMsg: "",
        stale: false,
        isImage: true,
        statusText: "image preview",
        totalLines: 0,
        size: 0,
      });
      ctx.applyTabToEditor(tab, null);
      if (isMobileViewport() && !preserveScroll) {
        setSidebarCollapsed(true, false);
      }
      return;
    }
    const data = await api("/file?path=" + encodeURIComponent(path));
    if (seq !== openFileSeq) return;
    const tab = ctx.ensureTab(data.path, {
      content: data.content,
      savedContent: data.content,
      dirty: false,
      externalConflict: false,
      externalConflictMsg: "",
      stale: false,
      statusText: `${data.totalLines} lines · ${data.size} bytes`,
      totalLines: data.totalLines,
      size: data.size,
    });
    defaultMarkdownMode(tab, lineNum, userInitiated);
    ctx.applyTabToEditor(tab, lineNum);
    if (preserveScroll) {
      const maxPos = editor.value.length;
      editor.setSelectionRange(Math.min(prevSelStart, maxPos), Math.min(prevSelEnd, maxPos));
      editor.scrollTop = prevScrollTop;
      syncEditorScroll();
      if (previewEl && tab.preview) {
        tab.previewScrollTop = prevPreviewScrollTop;
        previewEl.scrollTop = prevPreviewScrollTop;
      }
      updateCursor();
    } else if (!lineNum) {
      editor.setSelectionRange(0, 0);
      editor.scrollTop = 0;
      syncEditorScroll();
      if (previewEl) {
        tab.previewScrollTop = 0;
        previewEl.scrollTop = 0;
      }
      updateCursor();
    }
    if (isMobileViewport() && !preserveScroll) {
      setSidebarCollapsed(true, false);
    }
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function saveFile() {
  if (!state.currentPath) return;
  const savingPath = state.currentPath;
  const savingContent = editor.value;
  state.lastSelfWritePath = savingPath;
  state.lastSelfWriteAt = Date.now();
  try {
    const data = await api("/file", {
      method: "PUT",
      body: { path: savingPath, content: savingContent },
    });
    const tab = ctx.getTab(savingPath);
    const savedStillClean = state.currentPath !== savingPath || editor.value === savingContent;
    if (tab) {
      tab.savedContent = savingContent;
      tab.dirty = !savedStillClean;
      tab.content = savedStillClean ? savingContent : editor.value;
      tab.externalConflict = false;
      tab.externalConflictMsg = "";
      tab.size = data.bytes;
      tab.statusText = `${countLinesFast(savingContent)} lines · ${data.bytes} bytes`;
    }
    if (state.currentPath === savingPath) {
      ctx.clearExternalConflict();
      if (savedStillClean) state.dirty = false;
    }
    ctx.renderTabs();
    setStatus(`saved ${data.bytes} bytes at ${new Date().toLocaleTimeString()}`);
    // Auto-check syntax on save
    checkSyntax();
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function checkSyntax() {
  if (!state.currentPath) return;
  try {
    const res = await api("/validate?path=" + encodeURIComponent(state.currentPath));
    syntaxBanner.classList.remove("hidden");
    if (res.check === "none") {
      syntaxBanner.className = "syntax-banner info";
      const label = res.language && res.language !== "unknown" ? res.language : "this file type";
      syntaxBanner.textContent = `No syntax checker for ${label}`;
      setTimeout(() => {
        if (syntaxBanner.classList.contains("info")) {
          syntaxBanner.classList.add("hidden");
        }
      }, 4000);
    } else if (res.valid) {
      syntaxBanner.className = "syntax-banner success";
      syntaxBanner.textContent =
        res.check === "delimiters"
          ? `✓ Delimiters OK (${res.language})`
          : `✓ Syntax OK (${res.language})`;
      setTimeout(() => {
        if (syntaxBanner.classList.contains("success")) {
          syntaxBanner.classList.add("hidden");
        }
      }, 4000);
    } else {
      syntaxBanner.className = "syntax-banner";
      let msg =
        res.check === "delimiters"
          ? `Delimiter Errors (${res.language}):\n`
          : `Syntax Errors (${res.language}):\n`;
      for (const e of res.errors || []) {
        msg += `• Line ${e.line}, Col ${e.col}: ${e.message}\n`;
      }
      syntaxBanner.textContent = msg.trim();
    }
  } catch (err) {
    setStatus(err.message, true);
  }
}

export function updateCursor() {
  const pos = editor.selectionStart;
  const before = editor.value.slice(0, pos);
  const line = before.split("\n").length;
  const col = pos - before.lastIndexOf("\n");
  $("cursor").textContent = `Ln ${line}, Col ${col}`;
}

// Insert text while preserving browser native Undo/Redo history (Ctrl+Z).
export function insertEditorText(text, selStart, selEnd) {
  editor.focus();
  editor.setSelectionRange(selStart, selEnd);
  let inserted = false;
  try {
    inserted = document.execCommand("insertText", false, text);
  } catch (_) {
    inserted = false;
  }
  if (!inserted) {
    editor.setRangeText(text, selStart, selEnd, "end");
    ctx.markDirty();
  }
}

export function bindEditorListeners() {
  // Sync line number and highlight overlay scroll with editor
  editor.addEventListener("scroll", () => {
    syncEditorScroll();
  });

  editor.addEventListener("input", () => {
    refreshHighlight();
    ctx.markDirty();
  });
  editor.addEventListener("click", updateCursor);
  editor.addEventListener("keyup", updateCursor);
  editor.addEventListener("keydown", (ev) => {
    if ((ev.ctrlKey || ev.metaKey) && ev.key.toLowerCase() === "s") {
      ev.preventDefault();
      saveFile();
      return;
    }
    if (ev.key === "Tab") {
      ev.preventDefault();
      const start = editor.selectionStart;
      const end = editor.selectionEnd;
      if (ev.shiftKey) {
        const before = editor.value.slice(0, start);
        const lineStart = before.lastIndexOf("\n") + 1;
        const linePrefix = editor.value.slice(lineStart, lineStart + 2);
        const removeLen =
          linePrefix === "  "
            ? 2
            : editor.value[lineStart] === " " || editor.value[lineStart] === "\t"
            ? 1
            : 0;
        if (removeLen > 0) {
          insertEditorText("", lineStart, lineStart + removeLen);
          editor.setSelectionRange(Math.max(lineStart, start - removeLen), Math.max(lineStart, end - removeLen));
        }
        return;
      }
      insertEditorText("  ", start, end);
      return;
    }
    if (ev.key === "Enter") {
      const start = editor.selectionStart;
      const end = editor.selectionEnd;
      const before = editor.value.slice(0, start);
      const lineStart = before.lastIndexOf("\n") + 1;
      const currentLine = before.slice(lineStart);
      const indentMatch = currentLine.match(/^[ \t]*/);
      const indent = indentMatch ? indentMatch[0] : "";
      if (indent.length > 0) {
        ev.preventDefault();
        insertEditorText("\n" + indent, start, end);
      }
    }
  });
}
