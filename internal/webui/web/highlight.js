// highlight.js — Syntax highlight overlay backed by vendored highlight.js.

const EXT_TO_LANG = {
  go: "go",
  js: "javascript",
  mjs: "javascript",
  cjs: "javascript",
  jsx: "javascript",
  ts: "typescript",
  mts: "typescript",
  cts: "typescript",
  tsx: "typescript",
  json: "json",
  html: "xml",
  htm: "xml",
  xml: "xml",
  svg: "xml",
  vue: "xml",
  css: "css",
  scss: "css",
  yaml: "yaml",
  yml: "yaml",
  sh: "bash",
  bash: "bash",
  zsh: "bash",
  md: "markdown",
  markdown: "markdown",
};

const MAX_HIGHLIGHT_BYTES = 200 * 1024;

function escapeHTML(str) {
  return str
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;");
}

export function detectLanguage(path) {
  if (!path) return "";
  const base = path.split("/").pop().toLowerCase();
  if (base === "makefile" || base === ".bashrc" || base === ".zshrc" || base === ".env") {
    return "bash";
  }
  const dot = base.lastIndexOf(".");
  if (dot < 0) return "";
  const ext = base.slice(dot + 1);
  return EXT_TO_LANG[ext] || "";
}

export function updateHighlight(editorEl, codeEl, path) {
  if (!editorEl || !codeEl) return;
  const text = editorEl.value;
  // Trailing newline keeps the <pre> height aligned when the buffer ends with "\n".
  const padded = text.endsWith("\n") ? text + " " : text;

  const lang = detectLanguage(path);
  const hljs = window.hljs;
  if (!hljs || !lang || text.length > MAX_HIGHLIGHT_BYTES || !hljs.getLanguage(lang)) {
    codeEl.textContent = padded;
    codeEl.className = "";
    return;
  }

  try {
    const result = hljs.highlight(padded, { language: lang, ignoreIllegals: true });
    codeEl.innerHTML = result.value;
    codeEl.className = `language-${lang}`;
  } catch (_) {
    codeEl.innerHTML = escapeHTML(padded);
    codeEl.className = "";
  }
}

export function syncHighlightScroll(editorEl, preEl) {
  if (!editorEl || !preEl) return;
  preEl.scrollTop = editorEl.scrollTop;
  preEl.scrollLeft = editorEl.scrollLeft;
}
