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

function shortSlotName(slot) {
  if (!slot) return "default";
  const parts = String(slot).split("/");
  return parts[parts.length - 1] || slot;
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

    if (data?.last_activity) {
      const la = data.last_activity;
      const bar = el("div", "handoff-meta");
      const parts = [
        "Last activity:",
        la.tool,
        la.target,
        la.from_client ? `by ${la.from_client}` : "",
        formatTime(la.at),
      ].filter(Boolean);
      bar.textContent = parts.join(" ");
      body.appendChild(bar);
    }

    const activeSlot = data?.active?.slot || "";
    for (const note of notes) {
      const card = el("article", "handoff-card" + (note.slot === activeSlot ? " is-active" : ""));
      const head = el("div", "handoff-card-head");
      const left = el("div", "handoff-card-title");
      const slotEl = el("span", "handoff-slot", shortSlotName(note.slot));
      if (note.slot) slotEl.title = note.slot;
      left.appendChild(slotEl);
      const st = String(note.status || "in_progress");
      left.appendChild(el("span", `handoff-badge is-${st}`, st));
      if (note.baseline_unverified) {
        left.appendChild(el("span", "handoff-badge is-unverified", "unverified"));
      }
      const updatedMs = note.updated_at ? Date.parse(note.updated_at) : NaN;
      if (!Number.isNaN(updatedMs) && Date.now() - updatedMs > 14 * 24 * 60 * 60 * 1000) {
        left.appendChild(el("span", "handoff-badge is-expired", "expired"));
      }
      head.appendChild(left);

      const right = el("div", "handoff-card-actions");
      const meta = [note.from_client, formatTime(note.updated_at)].filter(Boolean).join(" • ");
      if (meta) right.appendChild(el("span", "handoff-meta", meta));
      if (st !== "done") {
        const doneBtn = el("button", "btn btn-sm handoff-slot-del", "Done");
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
      const delBtn = el("button", "btn btn-sm handoff-slot-del", "Delete");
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

      const baseParts = [];
      if (note.base_branch) baseParts.push(note.base_branch);
      if (note.base_commit) baseParts.push(String(note.base_commit).slice(0, 7));
      if (baseParts.length > 0) {
        const baseEl = el("div", "handoff-baseline");
        baseEl.appendChild(el("span", "handoff-sec-label", "Baseline: "));
        baseEl.appendChild(el("code", "", baseParts.join(" @ ")));
        card.appendChild(baseEl);
      }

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
