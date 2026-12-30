// handoff.js — Lightweight read/clear panel for cross-client handoff notes
// Backed by GET /api/handoff and DELETE /api/handoff.

import { $, api, setStatus } from "./core.js";
import { uiConfirm } from "./dialog.js";

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined && text !== null) node.textContent = String(text);
  return node;
}

function renderListSection(parent, title, items, kind = "") {
  if (!Array.isArray(items) || items.length === 0) return;
  const sec = el("div", "handoff-section" + (kind ? ` is-${kind}` : ""));
  sec.appendChild(el("div", "handoff-sec-label", title));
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

let handoffSeq = 0;

export async function loadHandoff({ silent = false } = {}) {
  const body = $("handoffContent");
  const status = $("handoffStatus");
  const btnClear = $("btnHandoffClear");
  if (!body) return;

  const seq = ++handoffSeq;
  if (!silent && status) status.textContent = "Loading…";
  try {
    const data = await api("/handoff");
    if (seq !== handoffSeq) return;
    body.innerHTML = "";
    const notes = Array.isArray(data?.notes) ? data.notes : [];
    if (!data?.enabled) {
      if (status) status.textContent = "Handoff disabled";
      if (btnClear) btnClear.disabled = true;
      body.appendChild(el("div", "logs-empty", "Handoff store is not configured on this server."));
      return;
    }
    if (data?.corrupt) {
      if (status) status.textContent = "Corrupt store";
      if (btnClear) btnClear.disabled = false;
      body.appendChild(el("div", "logs-empty", "Handoff note file is unreadable JSON. You can clear it to reset."));
      return;
    }
    if (notes.length === 0) {
      if (status) status.textContent = "No notes saved";
      if (btnClear) btnClear.disabled = true;
      body.appendChild(el("div", "logs-empty", "No handoff notes saved for this workspace yet."));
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
    for (const note of notes) {
      const st = String(note.status || "in_progress");
      const isActive = note.slot === activeSlot && st !== "done";
      const cardCls = "handoff-card" + (isActive ? " is-active" : "") + (st === "done" ? " is-done" : "");
      const card = el("article", cardCls);

      // Row 1: Title + status badges (left) & actions (right)
      const head = el("div", "handoff-card-head");
      const left = el("div", "handoff-card-title");
      const slotEl = el("span", "handoff-slot", shortSlotName(note.slot));
      if (note.slot) slotEl.title = note.slot;
      left.appendChild(slotEl);
      left.appendChild(el("span", `handoff-badge is-${st}`, st.replace("_", " ")));
      if (note.baseline_unverified) {
        left.appendChild(el("span", "handoff-badge is-unverified", "unverified"));
      }
      const updatedMs = note.updated_at ? Date.parse(note.updated_at) : NaN;
      if (!Number.isNaN(updatedMs) && Date.now() - updatedMs > 14 * 24 * 60 * 60 * 1000) {
        left.appendChild(el("span", "handoff-badge is-expired", "expired"));
      }
      head.appendChild(left);

      const right = el("div", "handoff-card-actions");
      if (st !== "done") {
        const doneBtn = el("button", "ghost handoff-action-btn", "Mark done");
        doneBtn.type = "button";
        doneBtn.title = `Mark slot ${note.slot} as done`;
        doneBtn.addEventListener("click", async () => {
          try {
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
      delBtn.title = `Delete slot ${note.slot}`;
      delBtn.addEventListener("click", async () => {
        const ok = await uiConfirm(`Delete handoff slot "${note.slot}"?`, {
          title: "Delete handoff slot",
          confirmLabel: "Delete",
          danger: true,
        });
        if (!ok) return;
        try {
          await api(`/handoff?slot=${encodeURIComponent(note.slot)}`, { method: "DELETE" });
          await loadHandoff();
        } catch (err) {
          setStatus("handoff delete: " + err.message, true);
        }
      });
      right.appendChild(delBtn);
      head.appendChild(right);
      card.appendChild(head);

      // Row 2: Client, timestamp & git baseline separated from title/actions
      const metaParts = [];
      if (note.from_client) metaParts.push(note.from_client);
      if (note.updated_at) metaParts.push(formatTime(note.updated_at));
      const baseParts = [];
      if (note.base_branch) baseParts.push(note.base_branch);
      if (note.base_commit) baseParts.push(String(note.base_commit).slice(0, 7));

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
        card.appendChild(metaRow);
      }

      // Row 3: Summary body
      if (note.summary) {
        card.appendChild(el("p", "handoff-summary", note.summary));
      }

      // Row 4: Full task_ref chip (only when different from short display)
      if (note.task_ref) {
        const ref = el("div", "handoff-ref");
        ref.appendChild(el("span", "handoff-sec-label", "Task"));
        ref.appendChild(el("code", "handoff-ref-code", note.task_ref));
        card.appendChild(ref);
      }

      // Row 5: Structured detail sections
      const hasLists = (note.next_steps?.length || note.blockers?.length || note.decisions?.length || note.do_not?.length);
      if (hasLists) {
        const grid = el("div", "handoff-sections");
        renderListSection(grid, "Next steps", note.next_steps, "next");
        renderListSection(grid, "Blockers", note.blockers, "blocker");
        renderListSection(grid, "Decisions", note.decisions, "decision");
        renderListSection(grid, "Do not", note.do_not, "donot");
        card.appendChild(grid);
      }
      body.appendChild(card);
    }
  } catch (err) {
    if (seq !== handoffSeq) return;
    if (status) status.textContent = "Error";
    setStatus("handoff: " + err.message, true);
  }
}

export function bindHandoffListeners() {
  const btnClear = $("btnHandoffClear");
  if (!btnClear) return;
  btnClear.addEventListener("click", async () => {
    const ok = await uiConfirm("Clear all handoff notes for this workspace?", {
      title: "Clear handoff",
      confirmLabel: "Clear",
      danger: true,
    });
    if (!ok) return;
    try {
      await api("/handoff", { method: "DELETE" });
      await loadHandoff();
    } catch (err) {
      setStatus("handoff clear: " + err.message, true);
    }
  });
}
