import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

// Minimal DOM stub because core.js queries elements at module load time.
globalThis.document = {
  getElementById: () => null,
  querySelector: () => null,
  querySelectorAll: () => [],
  createElement: () => ({ style: {}, classList: { add() {}, remove() {} }, appendChild() {} }),
  documentElement: { setAttribute() {}, getAttribute: () => null },
  body: { classList: { add() {}, remove() {}, toggle() {} } },
  addEventListener() {},
};
globalThis.window = globalThis.window || { matchMedia: () => ({ matches: false, addEventListener() {} }), addEventListener() {} };
globalThis.localStorage = globalThis.localStorage || { getItem: () => null, setItem() {}, removeItem() {} };

const { renderMermaid } = await import("./mermaid.js");

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(__dirname, "../../..");

function extractMermaidBlocks(md) {
  const blocks = [];
  const re = /```mermaid\r?\n([\s\S]*?)```/g;
  let m;
  while ((m = re.exec(md)) !== null) {
    blocks.push(m[1]);
  }
  return blocks;
}

test("all 15 diagrams in mermaid.md render valid SVG", () => {
  const mdPath = path.join(repoRoot, "mermaid.md");
  const md = fs.readFileSync(mdPath, "utf8");
  const blocks = extractMermaidBlocks(md);
  assert.equal(blocks.length, 15, `expected 15 mermaid blocks, got ${blocks.length}`);

  for (let i = 0; i < blocks.length; i++) {
    const svg = renderMermaid(blocks[i]);
    assert.ok(svg.startsWith("<svg "), `block #${i + 1} did not start with <svg`);
    assert.ok(svg.endsWith("</svg>"), `block #${i + 1} did not end with </svg>`);
    assert.ok(!/<script\b/i.test(svg), `block #${i + 1} contains <script>`);
    assert.ok(!/<foreignObject\b/i.test(svg), `block #${i + 1} contains <foreignObject>`);
    assert.ok(!/<[^>]*\son[a-z]+\s*=/i.test(svg), `block #${i + 1} contains inline event handler`);
  }
});

test("unsupported syntax returns empty string", () => {
  assert.equal(renderMermaid("unsupportedDiagram\n  a --> b"), "");
  assert.equal(renderMermaid('treemap-beta\n"a": 10'), "");
});

test("treeView supports root + box-drawing hierarchy, ## annotations, :::highlight, and icon(none)", () => {
  const src = `treeView-beta
project/ ## root dir
├── src/
│   └── index.ts :::highlight ## entry point
└── README.md icon(none) ## docs`;

  const svg = renderMermaid(src);
  assert.ok(svg.includes('class="mm-svg mm-treeview"'));
  assert.ok(svg.includes("project/"));
  assert.ok(svg.includes("root dir"));
  assert.ok(svg.includes("entry point"));
  assert.ok(svg.includes('class="mm-tv-highlight"'));
  assert.ok(svg.includes('class="mm-tv-line"'));
  assert.ok(svg.includes("docs"));
});

test("treeView escapes XSS in labels and annotations and returns empty when no nodes", () => {
  assert.equal(renderMermaid("treeView\n"), "");
  const src = `---
showIcons: false
title: "<script>bad</script>"
---
treeView
src/ ## <b>desc</b>
  "<img src=x onerror=1>" ## "test"`;
  const svg = renderMermaid(src);
  assert.ok(svg.startsWith("<svg "));
  assert.ok(!svg.includes("<script>"));
  assert.ok(!svg.includes("<img "));
  assert.ok(!/<[^>]*\son[a-z]+\s*=/i.test(svg));
  assert.ok(svg.includes("&lt;script&gt;bad&lt;/script&gt;"));
  assert.ok(svg.includes("&lt;b&gt;desc&lt;/b&gt;"));
});
