// handoff.js — Collapsible cross-client handoff panel
// Backed by GET /api/handoff, PATCH /api/handoff, and DELETE /api/handoff.

import { $, api, setStatus } from "./core.js";
import { uiConfirm } from "./dialog.js";

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function chevronSvg() {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", "icon handoff-chevron");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(ns, "path");
  path.setAttribute("d", "m9 6 6 6-6 6");
  svg.appendChild(path);
  return svg;
}

function renderListSection(parent, title, items, kind = "") {
  if (!Array.isArray(items) || items.length === 0) return;
  const sec = el("div", "handoff-section" + (kind ? ` is-${kind}` : ""));
  const label = el("div", "handoff-sec-head");
  label.appendChild(el("span", "handoff-sec-label", title));
  label.appendChild(el("span", "handoff-sec-count", String(items.length)));
  sec.appendChild(label);
  const ul = el("ul", "handoff-list");
  for (const item of items) {
    ul.appendChild(el("li", "", item));
  }
  sec.appendChild(ul);
  parent.appendChild(sec);
}

function formatTime(iso) {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return d.toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
  });
}

function shortSlotName(slot) {
  if (!slot) return "default";
  const parts = String(slot).split("/");
  return parts[parts.length - 1] || slot;
}

// Keep user expand/collapse choices across refreshes (per slot).
const slotExpandedState = new Map();
let lastRenderedSlots = [];

function isSlotExpanded(note, activeSlot) {
  const slot = note.slot || "default";
  if (slotExpandedState.has(slot)) return slotExpandedState.get(slot);
  const st = String(note.status || "in_progress");
  if (st === "done") return false;
  if (note.slot === activeSlot) return true;
  return st === "in_progress" || st === "blocked";
}

function syncToggleAllButton() {
  const btn = $("btnHandoffToggleAll");
  if (!btn) return;
  if (lastRenderedSlots.length === 0) {
    btn.hidden = true;
    return;
  }
  btn.hidden = false;
  const anyExpanded = lastRenderedSlots.some((s) => slotExpandedState.get(s) === true);
  btn.textContent = anyExpanded ? "Collapse all" : "Expand all";
  btn.setAttribute("aria-label", anyExpanded ? "Collapse all handoff cards" : "Expand all handoff cards");
}

function ensureToolbarControls() {
  const toolbar = document.querySelector(".handoff-toolbar");
  const btnClear = $("btnHandoffClear");
  if (!toolbar || !btnClear) return;
  if ($("btnHandoffToggleAll")) return;

  let actions = toolbar.querySelector(".handoff-toolbar-actions");
  if (!actions) {
    actions = el("div", "handoff-toolbar-actions");
    toolbar.insertBefore(actions, btnClear);
    actions.appendChild(btnClear);
  }
  const toggleBtn = el("button", "ghost handoff-toggle-all", "Collapse all");
  toggleBtn.id = "btnHandoffToggleAll";
  toggleBtn.type = "button";
  toggleBtn.hidden = true;
  toggleBtn.addEventListener("click", () => {
    const anyExpanded = lastRenderedSlots.some((s) => slotExpandedState.get(s) === true);
    const next = !anyExpanded;
    for (const s of lastRenderedSlots) {
      slotExpandedState.set(s, next);
    }
    const cards = document.querySelectorAll("#handoffContent .handoff-card[data-slot]");
    for (const card of cards) {
      setCardExpanded(card, next);
    }
    syncToggleAllButton();
  });
  actions.insertBefore(toggleBtn, btnClear);
}

function setCardExpanded(card, expanded) {
  card.classList.toggle("is-expanded", expanded);
  card.classList.toggle("is-collapsed", !expanded);
  const toggle = card.querySelector(".handoff-card-toggle");
  if (toggle) toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
  const body = card.querySelector(".handoff-card-body");
  if (body) body.hidden = !expanded;
  const preview = card.querySelector(".handoff-preview");
  if (preview) preview.hidden = expanded;
}

let handoffSeq = 0;

export async function loadHandoff({ silent = false } = {}) {
  const body = $("handoffContent");
  const status = $("handoffStatus");
  const btnClear = $("btnHandoffClear");
  if (!body) return;

  ensureToolbarControls();

  const seq = ++handoffSeq;
  if (!silent && status) status.textContent = "Loading…";
  try {
    const data = await api("/handoff");
    if (seq !== handoffSeq) return;
    body.innerHTML = "";
    lastRenderedSlots = [];
    const notes = Array.isArray(data?.notes) ? data.notes : [];
    if (!data?.enabled) {
      if (status) status.textContent = "Handoff disabled";
      if (btnClear) btnClear.disabled = true;
      syncToggleAllButton();
      body.appendChild(el("div", "logs-empty", "Handoff disabled."));
      return;
    }
    if (data?.corrupt) {
      if (status) status.textContent = "Corrupt store";
      if (btnClear) btnClear.disabled = false;
      syncToggleAllButton();
      body.appendChild(el("div", "logs-empty", "Corrupt handoff file. Clear to reset."));
      return;
    }
    if (notes.length === 0) {
      if (status) status.textContent = "No notes saved";
      if (btnClear) btnClear.disabled = true;
      syncToggleAllButton();
      body.appendChild(el("div", "logs-empty", "No handoff notes."));
      return;
    }

    if (btnClear) btnClear.disabled = false;
    if (status) status.textContent = `${notes.length} slot${notes.length === 1 ? "" : "s"}`;

    if (data?.last_activity) {
      const la = data.last_activity;
      const bar = el("div", "handoff-activity");
      const laLeft = el("div", "handoff-activity-main");
      laLeft.appendChild(el("span", "handoff-sec-label", "Last activity"));
      if (la.tool) laLeft.appendChild(el("span", "handoff-chip is-tool", la.tool));
      if (la.target) {
        const tgt = el("code", "handoff-activity-target", la.target);
        tgt.title = la.target;
        laLeft.appendChild(tgt);
      }
      bar.appendChild(laLeft);
      const laMeta = el("span", "handoff-meta", [la.from_client, formatTime(la.at)].filter(Boolean).join(" • "));
      if (la.at) laMeta.title = la.at;
      bar.appendChild(laMeta);
      body.appendChild(bar);
    }

    const activeSlot = data?.active?.slot || "";
    const seenSlots = new Set();
    for (const note of notes) {
      const slotKey = note.slot || "default";
      seenSlots.add(slotKey);
      lastRenderedSlots.push(slotKey);

      const st = String(note.status || "in_progress");
      const isActive = note.slot === activeSlot && st !== "done";
      const expanded = isSlotExpanded(note, activeSlot);
      slotExpandedState.set(slotKey, expanded);

      const cardCls =
        "handoff-card" +
        (isActive ? " is-active" : "") +
        (st === "done" ? " is-done" : "") +
        (expanded ? " is-expanded" : " is-collapsed");
      const card = el("article", cardCls);
      card.dataset.slot = slotKey;

      // Header row: collapsible toggle button (left) + actions (right)
      const head = el("div", "handoff-card-head");
      const toggle = el("button", "handoff-card-toggle");
      toggle.type = "button";
      toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
      toggle.setAttribute("aria-label", `Toggle handoff slot ${shortSlotName(note.slot)}`);
      toggle.appendChild(chevronSvg());

      const titleGroup = el("div", "handoff-card-title");
      const slotEl = el("span", "handoff-slot", shortSlotName(note.slot));
      if (note.slot) slotEl.title = note.slot;
      titleGroup.appendChild(slotEl);
      titleGroup.appendChild(el("span", `handoff-badge is-${st}`, st.replace("_", " ")));
      if (note.baseline_unverified) {
        const unverified = el("span", "handoff-badge is-unverified", "unverified");
        unverified.title = "Baseline unverified";
        titleGroup.appendChild(unverified);
      }
      const updatedMs = note.updated_at ? Date.parse(note.updated_at) : NaN;
      if (!Number.isNaN(updatedMs) && Date.now() - updatedMs > 14 * 24 * 60 * 60 * 1000) {
        titleGroup.appendChild(el("span", "handoff-badge is-expired", "expired"));
      }
      toggle.appendChild(titleGroup);
      head.appendChild(toggle);

      const right = el("div", "handoff-card-actions");
      if (st !== "done") {
        const doneBtn = el("button", "ghost handoff-action-btn", "Mark done");
        doneBtn.type = "button";
        doneBtn.addEventListener("click", async (e) => {
          e.stopPropagation();
          try {
            slotExpandedState.set(slotKey, false);
            await api(`/handoff?slot=${encodeURIComponent(note.slot)}`, { method: "PATCH" });
            await loadHandoff();
          } catch (err) {
            setStatus("handoff done: " + err.message, true);
          }
        });
        right.appendChild(doneBtn);
      }
      const delBtn = el("button", "ghost danger handoff-action-btn", "Delete");
      delBtn.type = "button";
      delBtn.addEventListener("click", async (e) => {
        e.stopPropagation();
        const ok = await uiConfirm(`Delete handoff slot "${note.slot}"?`, {
          title: "Delete handoff slot",
          okLabel: "Delete",
          danger: true,
        });
        if (!ok) return;
        try {
          slotExpandedState.delete(slotKey);
          await api(`/handoff?slot=${encodeURIComponent(note.slot)}`, { method: "DELETE" });
          await loadHandoff();
        } catch (err) {
          setStatus("handoff delete: " + err.message, true);
        }
      });
      right.appendChild(delBtn);
      head.appendChild(right);
      card.appendChild(head);

      // Collapsed preview: compact 1-line summary + metadata
      const metaParts = [];
      if (note.from_client) metaParts.push(note.from_client);
      if (note.updated_at) metaParts.push(formatTime(note.updated_at));
      const baseParts = [];
      if (note.base_branch) baseParts.push(note.base_branch);
      if (note.base_commit) baseParts.push(String(note.base_commit).slice(0, 7));

      const preview = el("div", "handoff-preview");
      preview.hidden = expanded;
      if (note.summary) {
        preview.appendChild(el("div", "handoff-preview-text", note.summary));
      } else if (metaParts.length > 0) {
        preview.appendChild(el("div", "handoff-preview-text", metaParts.join(" • ")));
      }
      const sectionCounts = [
        note.next_steps?.length ? `${note.next_steps.length} next` : "",
        note.blockers?.length ? `${note.blockers.length} ${note.blockers.length === 1 ? "blocker" : "blockers"}` : "",
        note.decisions?.length ? `${note.decisions.length} ${note.decisions.length === 1 ? "decision" : "decisions"}` : "",
        note.do_not?.length ? `${note.do_not.length} ${note.do_not.length === 1 ? "rule" : "rules"}` : "",
      ].filter(Boolean);
      if (sectionCounts.length > 0 || baseParts.length > 0) {
        const previewMeta = el("div", "handoff-preview-meta");
        if (metaParts.length > 0 && note.summary) {
          previewMeta.appendChild(el("span", "handoff-meta", metaParts.join(" • ")));
        }
        if (sectionCounts.length > 0) {
          previewMeta.appendChild(el("span", "handoff-meta", sectionCounts.join(" · ")));
        }
        if (baseParts.length > 0) {
          previewMeta.appendChild(el("code", "handoff-chip", baseParts.join(" @ ")));
        }
        preview.appendChild(previewMeta);
      }
      card.appendChild(preview);

      // Expanded body
      const cardBody = el("div", "handoff-card-body");
      cardBody.hidden = !expanded;

      if (metaParts.length > 0 || baseParts.length > 0) {
        const metaRow = el("div", "handoff-meta-row");
        if (metaParts.length > 0) {
          const metaEl = el("span", "handoff-meta", metaParts.join(" • "));
          if (note.updated_at) metaEl.title = note.updated_at;
          metaRow.appendChild(metaEl);
        }
        if (baseParts.length > 0) {
          metaRow.appendChild(el("code", "handoff-chip", baseParts.join(" @ ")));
        }
        cardBody.appendChild(metaRow);
      }

      if (note.summary) {
        cardBody.appendChild(el("p", "handoff-summary", note.summary));
      }

      if (note.task_ref) {
        const ref = el("div", "handoff-ref");
        ref.appendChild(el("span", "handoff-sec-label", "Task"));
        ref.appendChild(el("code", "handoff-ref-code", note.task_ref));
        cardBody.appendChild(ref);
      }

      const hasLists = (note.next_steps?.length || note.blockers?.length || note.decisions?.length || note.do_not?.length);
      if (hasLists) {
        const grid = el("div", "handoff-sections");
        renderListSection(grid, "Next steps", note.next_steps, "next");
        renderListSection(grid, "Blockers", note.blockers, "blocker");
        renderListSection(grid, "Decisions", note.decisions, "decision");
        renderListSection(grid, "Do not", note.do_not, "donot");
        cardBody.appendChild(grid);
      }
      card.appendChild(cardBody);

      toggle.addEventListener("click", () => {
        const next = !card.classList.contains("is-expanded");
        slotExpandedState.set(slotKey, next);
        setCardExpanded(card, next);
        syncToggleAllButton();
      });

      preview.addEventListener("click", () => {
        slotExpandedState.set(slotKey, true);
        setCardExpanded(card, true);
        syncToggleAllButton();
      });

      body.appendChild(card);
    }

    // Prune stale slot state entries
    for (const k of slotExpandedState.keys()) {
      if (!seenSlots.has(k)) slotExpandedState.delete(k);
    }
    syncToggleAllButton();
  } catch (err) {
    if (seq !== handoffSeq) return;
    if (status) status.textContent = "Error";
    setStatus("handoff: " + err.message, true);
  }
}

export function bindHandoffListeners() {
  ensureToolbarControls();
  const btnClear = $("btnHandoffClear");
  if (!btnClear) return;
  btnClear.addEventListener("click", async () => {
    const ok = await uiConfirm("Clear all handoff notes?", {
      title: "Clear handoff",
      okLabel: "Clear",
      danger: true,
    });
    if (!ok) return;
    try {
      slotExpandedState.clear();
      await api("/handoff", { method: "DELETE" });
      await loadHandoff();
    } catch (err) {
      setStatus("handoff clear: " + err.message, true);
    }
  });
}
