import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const webDir = path.dirname(fileURLToPath(import.meta.url));
const read = (rel) => fs.readFileSync(path.join(webDir, rel), "utf8");

test("changes.js guards selectGroup against stale async renders", () => {
  const src = read("changes.js");
  assert.match(src, /let selectGroupSeq = 0;/);
  assert.match(src, /async function selectGroup\([\s\S]*?const seq = \+\+selectGroupSeq;/);
  assert.match(src, /if \(seq !== selectGroupSeq\) return;/);
});

test("logs.js clears Reconnecting… status on SSE open", () => {
  const src = read("logs.js");
  const m = src.match(/src\.onopen\s*=\s*\(\)\s*=>\s*\{([\s\S]*?)\};/);
  assert.ok(m, "expected src.onopen handler in logs.js");
  assert.match(m[1], /Reconnecting…/);
  assert.match(m[1], /textContent\s*=\s*""/);
});

test("tree.js badge classes match CSS definitions in 10-changes.css", () => {
  const treeSrc = read("tree.js");
  const cssSrc = read("css/10-changes.css");
  assert.match(treeSrc, /tree-badge tree-badge-\$\{chgBadge\}/);
  assert.match(cssSrc, /\.tree-badge\s*\{/);
  assert.match(cssSrc, /\.tree-badge-M\s*\{/);
  assert.match(cssSrc, /\.tree-badge-N\s*\{/);
});
