// markdown.js — Zero-dependency, XSS-safe Markdown parser & renderer
// for the Web UI Edit / Preview toggle.

import { escapeHtml } from "./core.js";
import { renderMermaid } from "./mermaid.js";

const MD_EXT_RE = /\.(md|markdown|mdown|mkd)$/i;

/**
 * Returns true if the given file path looks like a Markdown document.
 */
export function isMarkdownPath(path) {
  return typeof path === "string" && MD_EXT_RE.test(path);
}

/**
 * Resolves a relative Markdown link href against the currently open file path.
 * Strips #anchor and ?query, normalizes "." and "..", and keeps paths inside
 * the workspace root. Returns "" for external URLs or hash-only anchors.
 */
export function resolveRelativePath(basePath, rawHref) {
  const href = String(rawHref || "").trim();
  if (!href || href.startsWith("#")) return "";
  if (/^[a-zA-Z][a-zA-Z0-9+.-]*:/.test(href)) return "";

  const cleanHref = href.split("#")[0].split("?")[0];
  if (!cleanHref) return "";

  let baseParts = [];
  if (!cleanHref.startsWith("/") && basePath) {
    baseParts = String(basePath).split("/").filter(Boolean);
    baseParts.pop(); // drop current filename
  }

  const combined = baseParts.concat(cleanHref.replace(/^\/+/, "").split("/"));
  const resolved = [];
  for (const seg of combined) {
    let decoded = seg;
    try {
      decoded = decodeURIComponent(seg);
    } catch {
      return "";
    }
    if (!decoded || decoded === ".") continue;
    if (decoded === "..") {
      if (resolved.length) resolved.pop();
    } else if (!decoded.includes("/") && !decoded.includes("\\")) {
      resolved.push(decoded);
    }
  }
  return resolved.join("/");
}

/**
 * Allows only http:, https:, mailto:, hash anchors, and relative paths.
 * Blocks javascript:, data:, vbscript:, etc.
 */
export function sanitizeUrl(raw) {
  const url = String(raw || "").replace(/[\u0000-\u001f\u007f]+/g, "").trim();
  if (!url || /^[\\/]{2}/.test(url)) return "";
  if (url.startsWith("#") || url.startsWith("/") || url.startsWith("./") || url.startsWith("../")) {
    return url;
  }
  const schemeMatch = url.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
  if (!schemeMatch) {
    // Plain relative path like "docs/tools.md"
    return url;
  }
  const scheme = schemeMatch[1].toLowerCase();
  if (scheme === "http" || scheme === "https" || scheme === "mailto") {
    return url;
  }
  return "";
}

function renderInline(rawText) {
  // Extract inline code spans first so markdown syntax inside code is untouched.
  const codeTokens = [];
  let text = String(rawText).replace(/`([^`\n]+)`/g, (_, code) => {
    const idx = codeTokens.length;
    codeTokens.push(`<code>${escapeHtml(code)}</code>`);
    return `\u0000CODE${idx}\u0000`;
  });

  // Escape remaining HTML before applying inline formatting.
  text = escapeHtml(text);

  // Images: ![alt](url)
  text = text.replace(/!\[([^\]]*)\]\(([^)\s]+)(?:\s+&quot;[^&]*&quot;)?\)/g, (_, alt, rawUrl) => {
    const unescaped = rawUrl.replace(/&amp;/g, "&").replace(/&quot;/g, '"').replace(/&#39;/g, "'");
    const url = sanitizeUrl(unescaped);
    if (!url) return alt;
    return `<img src="${escapeHtml(url)}" alt="${alt}" loading="lazy">`;
  });

  // Links: [label](url)
  text = text.replace(/\[([^\]]+)\]\(([^)\s]+)(?:\s+&quot;[^&]*&quot;)?\)/g, (_, label, rawUrl) => {
    const unescaped = rawUrl.replace(/&amp;/g, "&").replace(/&quot;/g, '"').replace(/&#39;/g, "'");
    const url = sanitizeUrl(unescaped);
    if (!url) return label;
    const isExt = /^https?:\/\//i.test(url);
    const extra = isExt ? ` target="_blank" rel="noopener noreferrer"` : "";
    return `<a href="${escapeHtml(url)}"${extra}>${label}</a>`;
  });

  // Bold + italic (***text*** or ___text___)
  text = text.replace(/\*\*\*([^*]+)\*\*\*/g, "<strong><em>$1</em></strong>");
  text = text.replace(/___([^_]+)___/g, "<strong><em>$1</em></strong>");

  // Bold (**text** or __text__)
  text = text.replace(/\*\*([^*]+)\*\*/g, "<strong>$1</strong>");
  text = text.replace(/__([^_]+)__/g, "<strong>$1</strong>");

  // Italic (*text* or _text_)
  text = text.replace(/\*([^*\n]+)\*/g, "<em>$1</em>");
  text = text.replace(/(^|\s)_([^_\n]+)_(?=\s|$|[.,!?;:])/g, "$1<em>$2</em>");

  // Strikethrough (~~text~~)
  text = text.replace(/~~([^~]+)~~/g, "<del>$1</del>");

  // Restore inline code tokens.
  text = text.replace(/\u0000CODE(\d+)\u0000/g, (_, idx) => codeTokens[Number(idx)] || "");
  return text;
}

function splitTableRow(line) {
  let trimmed = line.trim();
  if (trimmed.startsWith("|")) trimmed = trimmed.slice(1);
  if (trimmed.endsWith("|")) trimmed = trimmed.slice(0, -1);
  return trimmed.split("|").map((cell) => cell.trim());
}

function parseTableAlignments(line) {
  const cells = splitTableRow(line);
  if (!cells.length) return null;
  const aligns = [];
  for (const c of cells) {
    if (!/^:?-{3,}:?$/.test(c)) return null;
    if (c.startsWith(":") && c.endsWith(":")) aligns.push("center");
    else if (c.endsWith(":")) aligns.push("right");
    else aligns.push("left");
  }
  return aligns;
}

function isHorizontalRule(line) {
  return /^(?: {0,3}([-*_])(?:\s*\1){2,})\s*$/.test(line);
}

function isBlockStart(lines, i) {
  const line = lines[i];
  if (/^\s*(```|~~~)/.test(line)) return true;
  if (/^\s{0,3}#{1,6}\s+/.test(line)) return true;
  if (/^\s{0,3}>\s?/.test(line)) return true;
  if (isHorizontalRule(line)) return true;
  if (/^\s*[-*+]\s+/.test(line)) return true;
  if (/^\s*\d+\.\s+/.test(line)) return true;
  if (/^\s*<div(?:\s+align=["']?(left|center|right)["']?)?\s*>\s*$/i.test(line)) return true;
  if (/^\s*<\/div>\s*$/i.test(line)) return true;
  if (i + 1 < lines.length && line.includes("|") && parseTableAlignments(lines[i + 1])) return true;
  return false;
}

/**
 * Renders Markdown source text into safe HTML for display in #mdPreview.
 */
const MAX_MARKDOWN_DEPTH = 16;

export function renderMarkdown(source, _depth = 0) {
  if (_depth > MAX_MARKDOWN_DEPTH) {
    return `<pre><code>${escapeHtml(String(source || ""))}</code></pre>`;
  }
  const lines = String(source || "").replace(/\r\n/g, "\n").split("\n");
  const out = [];
  let i = 0;

  while (i < lines.length) {
    const line = lines[i];

    // Blank line
    if (!line.trim()) {
      i++;
      continue;
    }

    // Safe <div align="..."> block wrapper (recursively renders inner Markdown)
    const divOpenMatch = line.match(/^\s*<div(?:\s+align=["']?(left|center|right)["']?)?\s*>\s*$/i);
    if (divOpenMatch) {
      const align = (divOpenMatch[1] || "").toLowerCase();
      const innerLines = [];
      let depth = 1;
      i++;
      while (i < lines.length) {
        if (/^\s*<div(?:\s+align=["']?(left|center|right)["']?)?\s*>\s*$/i.test(lines[i])) {
          depth++;
        } else if (/^\s*<\/div>\s*$/i.test(lines[i])) {
          depth--;
          if (depth === 0) {
            i++;
            break;
          }
        }
        innerLines.push(lines[i]);
        i++;
      }
      const cls = align ? ` class="md-align-${align}"` : "";
      out.push(`<div${cls}>${renderMarkdown(innerLines.join("\n"), _depth + 1)}</div>`);
      continue;
    }

    // Stray closing </div>
    if (/^\s*<\/div>\s*$/i.test(line)) {
      i++;
      continue;
    }

    // Fenced code block
    const fenceMatch = line.match(/^\s*(```|~~~)\s*([^\s`~]*)/);
    if (fenceMatch) {
      const fence = fenceMatch[1];
      const lang = fenceMatch[2] || "";
      const codeLines = [];
      i++;
      while (i < lines.length && !lines[i].trimStart().startsWith(fence)) {
        codeLines.push(lines[i]);
        i++;
      }
      if (i < lines.length) i++; // skip closing fence
      const rawCode = codeLines.join("\n");
      if (lang.toLowerCase() === "mermaid") {
        const svg = renderMermaid(rawCode);
        if (svg) {
          out.push(`<div class="md-mermaid"><span class="md-code-lang">mermaid</span>${svg}</div>`);
          continue;
        }
      }
      const langAttr = lang ? ` class="lang-${escapeHtml(lang)}"` : "";
      const badge = lang ? `<span class="md-code-lang">${escapeHtml(lang)}</span>` : "";
      out.push(`<div class="md-code-block">${badge}<pre><code${langAttr}>${escapeHtml(rawCode)}</code></pre></div>`);
      continue;
    }

    // Heading
    const headingMatch = line.match(/^\s{0,3}(#{1,6})\s+(.+?)\s*#*\s*$/);
    if (headingMatch) {
      const level = headingMatch[1].length;
      out.push(`<h${level}>${renderInline(headingMatch[2])}</h${level}>`);
      i++;
      continue;
    }

    // Horizontal rule
    if (isHorizontalRule(line)) {
      out.push("<hr>");
      i++;
      continue;
    }

    // Blockquote
    if (/^\s{0,3}>\s?/.test(line)) {
      const quoteLines = [];
      while (i < lines.length && /^\s{0,3}>\s?/.test(lines[i])) {
        quoteLines.push(lines[i].replace(/^\s{0,3}>\s?/, ""));
        i++;
      }
      out.push(`<blockquote>${renderMarkdown(quoteLines.join("\n"), _depth + 1)}</blockquote>`);
      continue;
    }

    // GFM Table
    if (i + 1 < lines.length && line.includes("|")) {
      const aligns = parseTableAlignments(lines[i + 1]);
      if (aligns) {
        const headers = splitTableRow(line);
        i += 2;
        const rows = [];
        while (i < lines.length && lines[i].trim() && lines[i].includes("|")) {
          rows.push(splitTableRow(lines[i]));
          i++;
        }
        const ths = headers
          .map((h, idx) => `<th style="text-align:${aligns[idx] || "left"}">${renderInline(h)}</th>`)
          .join("");
        const trs = rows
          .map((r) => {
            const tds = aligns
              .map((_, idx) => `<td style="text-align:${aligns[idx] || "left"}">${renderInline(r[idx] ?? "")}</td>`)
              .join("");
            return `<tr>${tds}</tr>`;
          })
          .join("");
        out.push(`<div class="table-scroll"><table class="md-table"><thead><tr>${ths}</tr></thead><tbody>${trs}</tbody></table></div>`);
        continue;
      }
    }

    // Unordered list / Task list
    if (/^\s*[-*+]\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^\s*[-*+]\s+/.test(lines[i])) {
        const rawParts = [lines[i].replace(/^\s*[-*+]\s+/, "")];
        i++;
        while (i < lines.length && lines[i].trim() && /^[ \t]+/.test(lines[i]) && !isBlockStart(lines, i)) {
          rawParts.push(lines[i].trim());
          i++;
        }
        const rawItem = rawParts.join(" ");
        const taskMatch = rawItem.match(/^\[( |x|X)\]\s+(.*)$/);
        if (taskMatch) {
          const checked = taskMatch[1].toLowerCase() === "x";
          items.push(`<li class="md-task"><input type="checkbox" disabled${checked ? " checked" : ""}> ${renderInline(taskMatch[2])}</li>`);
        } else {
          items.push(`<li>${renderInline(rawItem)}</li>`);
        }
      }
      out.push(`<ul>${items.join("")}</ul>`);
      continue;
    }

    // Ordered list
    if (/^\s*\d+\.\s+/.test(line)) {
      const items = [];
      while (i < lines.length && /^\s*\d+\.\s+/.test(lines[i])) {
        const rawParts = [lines[i].replace(/^\s*\d+\.\s+/, "")];
        i++;
        while (i < lines.length && lines[i].trim() && /^[ \t]+/.test(lines[i]) && !isBlockStart(lines, i)) {
          rawParts.push(lines[i].trim());
          i++;
        }
        items.push(`<li>${renderInline(rawParts.join(" "))}</li>`);
      }
      out.push(`<ol>${items.join("")}</ol>`);
      continue;
    }

    // Paragraph
    const paraLines = [];
    while (i < lines.length && lines[i].trim() && !isBlockStart(lines, i)) {
      paraLines.push(lines[i].trim());
      i++;
    }
    if (paraLines.length) {
      const imgLineRe = /^(?:!\[[^\]]*\]\([^)\s]+(?:\s+"[^"]*")?\)|\[!\[[^\]]*\]\([^)\s]+(?:\s+"[^"]*")?\)\]\([^)\s]+(?:\s+"[^"]*")?\))$/;
      const allImages = paraLines.length > 1 && paraLines.every((l) => imgLineRe.test(l));
      out.push(`<p>${paraLines.map(renderInline).join(allImages ? " " : "<br>")}</p>`);
    }
  }

  return out.join("\n");
}
