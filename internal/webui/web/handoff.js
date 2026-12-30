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

function renderListSection(parent, title, items) {
  if (!Array.isArray(items) || items.length === 0) return;
  const sec = el("div", "handoff-section");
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
  return d.toLocaleString();
}

export async function loadHandoff() {
  const body = $("handoffContent");
  const status = $("handoffStatus");
  const btnClear = $("btnHandoffClear");
  if (!body) return;

  if (status) status.textContent = "Loading…";
  try {
    const data = await api("/handoff");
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

    const activeSlot = data?.active?.slot || "";
    for (const note of notes) {
      const card = el("article", "handoff-card" + (note.slot === activeSlot ? " is-active" : ""));
      const head = el("div", "handoff-card-head");
      const left = el("div", "handoff-card-title");
      left.appendChild(el("span", "handoff-slot", note.slot || "default"));
      const st = String(note.status || "in_progress");
      left.appendChild(el("span", `handoff-badge is-${st}`, st));
      head.appendChild(left);

      const meta = [note.from_client, formatTime(note.updated_at)].filter(Boolean).join(" • ");
      if (meta) head.appendChild(el("span", "handoff-meta", meta));
      card.appendChild(head);

      if (note.summary) {
        card.appendChild(el("p", "handoff-summary", note.summary));
      }
      if (note.task_ref) {
        const ref = el("div", "handoff-ref");
        ref.appendChild(el("span", "handoff-sec-label", "Task: "));
        ref.appendChild(el("code", "", note.task_ref));
        card.appendChild(ref);
      }
      renderListSection(card, "Next steps", note.next_steps);
      renderListSection(card, "Blockers", note.blockers);
      renderListSection(card, "Decisions", note.decisions);
      renderListSection(card, "Do not", note.do_not);
      body.appendChild(card);
    }
  } catch (err) {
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
