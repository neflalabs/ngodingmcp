import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const read = (rel) => fs.readFileSync(path.join(here, rel), "utf8");

test("components barrel exports all composable UI helpers", () => {
  const src = read("components/index.js");
  for (const name of ["enhanceSelect", "enhanceToggle", "enhanceChecklistGroup", "createInlineConfirmButton"]) {
    assert.match(src, new RegExp(`export\\s*\\{\\s*${name}\\s*\\}`), `missing export ${name}`);
  }
});

test("select component preserves native select, ARIA listbox, keyboard nav, and auto-flip", () => {
  const src = read("components/select.js");
  assert.match(src, /role",\s*"listbox"/);
  assert.match(src, /role",\s*"option"/);
  assert.match(src, /aria-expanded/);
  assert.match(src, /aria-selected/);
  assert.match(src, /ArrowDown/);
  assert.match(src, /ArrowUp/);
  assert.match(src, /Escape/);
  assert.match(src, /is-up/);
  assert.match(src, /ui:sync/);
});

test("toggle component uses role=switch and supports ui:sync", () => {
  const src = read("components/toggle.js");
  assert.match(src, /role",\s*"switch"/);
  assert.match(src, /aria-checked/);
  assert.match(src, /ui:sync/);
});

test("checklist component renders custom SVG checkmarks and live count", () => {
  const src = read("components/checklist.js");
  assert.match(src, /ui-check-chip/);
  assert.match(src, /ui-check-box/);
  assert.match(src, /formatCount/);
});

test("11-components.css uses design tokens with zero hardcoded hex colors and cross-screen rules", () => {
  const css = read("css/11-components.css");
  assert.doesNotMatch(css, /#[0-9a-fA-F]{3,8}\b/, "unexpected hardcoded hex color in 11-components.css");
  for (const query of [
    "@media (hover: none), (pointer: coarse)",
    "@media (max-width: 720px)",
    "@media (max-width: 480px)",
    "@media (max-height: 500px) and (orientation: landscape)",
  ]) {
    assert.ok(css.includes(query), `missing responsive query: ${query}`);
  }
});

test("app.js wires all 5 native selects, 9 settings toggles, and hide-tool-groups checklist", () => {
  const app = read("app.js");
  for (const id of [
    "settingsRTKMode",
    "wsFormSensitive",
    "wsFormRunTier",
    "yoloDurationSelect",
    "shortcutsModeSelect",
    "settingsLoginFlashbang",
    "settingsRun",
    "settingsSensitive",
    "settingsLockScripts",
    "settingsDownload",
    "settingsRTKEnabled",
    "settingsRTKProcess",
    "settingsOAuth",
    "settingsAutoUpdateCheck",
  ]) {
    assert.ok(app.includes(`"${id}"`), `app.js missing composable wiring for ${id}`);
  }
  assert.match(app, /enhanceChecklistGroup/);
  assert.match(app, /syncSettingsComponents\(\)/);
});
