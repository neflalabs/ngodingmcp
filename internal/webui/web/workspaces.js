// workspaces.js — Workspace selector, CRUD modal, and workspace switching.

import { $, searchResults, state, api, setStatus, formatBytes, ctx, iconEl } from "./core.js";
import { uiConfirm, uiAlert } from "./dialog.js";

export const wsState = { data: null, busy: false };

function wsSensitiveLabel(allow) {
  return allow ? "sensitive files allowed" : "sensitive files blocked";
}

export function renderWorkspaceButton() {
  const d = wsState.data;
  if (!d) return;
  const name = $("wsName");
  name.textContent = d.activeName || "unsaved folder";
  name.classList.toggle("unsaved", !d.activeName);
  $("btnWorkspaces").title = "Switch workspace\n" + d.activeRoot;
  $("rootPath").textContent = d.activeRoot;
  $("rootPath").title = d.activeRoot;
}

export async function loadWorkspaces() {
  wsState.data = await api("/workspaces");
  renderWorkspaceButton();
  return wsState.data;
}

function renderActiveSessions(d) {
  const sessWrap = $("wsSessionsWrap");
  const sessList = $("wsSessionsList");
  if (!sessWrap || !sessList) return;
  const sessions = Array.isArray(d.activeSessions) ? d.activeSessions : [];
  sessList.innerHTML = "";
  if (sessions.length === 0) {
    sessWrap.classList.add("hidden");
    return;
  }
  for (const s of sessions) {
    const li = document.createElement("li");
    li.className = "ws-session-item";
    const idEl = document.createElement("code");
    idEl.textContent = s.shortId || "—";
    const target = document.createElement("span");
    target.textContent = s.name || s.root || "(default)";
    target.title = s.root || "";
    const timeEl = document.createElement("span");
    timeEl.className = "ws-session-time";
    const dt = s.lastSeen ? new Date(s.lastSeen) : null;
    timeEl.textContent = dt && !isNaN(dt.getTime()) ? dt.toLocaleTimeString() : (s.lastSeen || "");
    li.append(idEl, " · ", target, " · ", timeEl);
    if (s.label) {
      const labelEl = document.createElement("span");
      labelEl.className = "ws-session-label";
      labelEl.textContent = " (" + s.label + ")";
      li.append(labelEl);
    }
    sessList.appendChild(li);
  }
  sessWrap.classList.remove("hidden");
}

// Refresh only the Active Sessions list (used by SSE/polling while the modal
// is open) so live updates do not rebuild the workspace form/list mid-edit.
export async function refreshActiveSessions() {
  if (!$("workspacesModal").open || wsState.busy) return;
  try {
    const d = await api("/workspaces");
    if (!wsState.data) {
      wsState.data = d;
      renderWorkspaceButton();
    } else {
      wsState.data.activeSessions = d.activeSessions;
      wsState.data.runningProcesses = d.runningProcesses;
    }
    renderActiveSessions(d);
  } catch (_) {
    // Next SSE event or poll tick will retry.
  }
}

let sessionPollTimer = null;

function stopSessionPolling() {
  if (sessionPollTimer !== null) {
    clearInterval(sessionPollTimer);
    sessionPollTimer = null;
  }
}

function startSessionPolling() {
  stopSessionPolling();
  // SSE `sessions` events arrive immediately; this poll keeps last-seen
  // timestamps fresh and covers a dropped stream.
  sessionPollTimer = setInterval(() => {
    if (!$("workspacesModal").open) {
      stopSessionPolling();
      return;
    }
    refreshActiveSessions();
  }, 4000);
}

export function renderWorkspaces() {
  const d = wsState.data;
  if (!d) return;
  const active = $("wsActive");
  active.innerHTML = "";
  active.append("Active: ");
  const code = document.createElement("code");
  code.textContent = d.activeRoot;
  active.append(code);
  active.append(" · " + wsSensitiveLabel(d.effective.allowSensitive) + " · max " + formatBytes(d.effective.maxFileBytes) + " per file");

  const list = $("wsList");
  list.innerHTML = "";
  for (const w of d.workspaces) {
    const li = document.createElement("li");
    li.className = "ws-item" + (w.active ? " active" : "");

    const main = document.createElement("div");
    main.className = "ws-item-main";
    const nameRow = document.createElement("div");
    nameRow.className = "ws-item-name";
    nameRow.append(w.name);
    if (w.active) {
      const t = document.createElement("span");
      t.className = "ws-tag on";
      t.textContent = "active";
      nameRow.append(t);
    }
    if (w.missing) {
      const t = document.createElement("span");
      t.className = "ws-tag warn";
      t.textContent = "folder missing";
      nameRow.append(t);
    }
    const path = document.createElement("div");
    path.className = "ws-item-path";
    path.textContent = w.path;
    path.title = w.path;
    const meta = document.createElement("div");
    meta.className = "ws-item-meta";
    const sens = w.allowSensitive === null || w.allowSensitive === undefined
      ? "sensitive: default"
      : (w.allowSensitive ? "sensitive: allowed" : "sensitive: blocked");
    const max = w.maxFileBytes > 0 ? "max " + formatBytes(w.maxFileBytes) : "max: default";
    meta.textContent = sens + " · " + max;
    main.append(nameRow, path, meta);

    const actions = document.createElement("div");
    actions.className = "ws-item-actions";
    const open = document.createElement("button");
    open.className = "primary";
    open.textContent = w.active ? "active" : "open";
    open.disabled = w.active || w.missing || wsState.busy;
    open.addEventListener("click", () => switchWorkspace(w.name));
    const edit = document.createElement("button");
    edit.className = "ghost";
    edit.textContent = "edit";
    edit.addEventListener("click", () => editWorkspace(w));
    const del = document.createElement("button");
    del.className = "ghost danger";
    del.appendChild(iconEl("x"));
    del.title = "Remove from the list (the folder is not touched)";
    del.addEventListener("click", () => deleteWorkspace(w.name));
    actions.append(open, edit, del);

    li.append(main, actions);
    list.appendChild(li);
  }

  const warn = $("wsProcWarn");
  if (d.runningProcesses && d.runningProcesses.length) {
    warn.textContent = "Running background processes (" + d.runningProcesses.join(", ") +
      ") belong to the current workspace and will be stopped when you switch.";
    warn.classList.remove("hidden");
  } else {
    warn.classList.add("hidden");
  }

  renderActiveSessions(d);

  $("wsDefaults").textContent = "Defaults: " + wsSensitiveLabel(d.defaults.allowSensitive) +
    ", max " + formatBytes(d.defaults.maxFileBytes) + " per file. Empty settings inherit these.";
}

export function resetWorkspaceForm() {
  $("wsOriginal").value = "";
  $("wsFormTitle").textContent = "Add workspace";
  $("wsFormName").value = "";
  $("wsFormPath").value = "";
  $("wsFormSensitive").value = "";
  $("wsFormMaxMB").value = "";
  $("btnWsCancelEdit").classList.add("hidden");
}

function editWorkspace(w) {
  $("wsOriginal").value = w.name;
  $("wsFormTitle").textContent = "Edit “" + w.name + "”";
  $("wsFormName").value = w.name;
  $("wsFormPath").value = w.path;
  $("wsFormSensitive").value = w.allowSensitive === null || w.allowSensitive === undefined
    ? "" : (w.allowSensitive ? "allow" : "block");
  $("wsFormMaxMB").value = w.maxFileBytes > 0 ? String(+(w.maxFileBytes / 1048576).toFixed(2)) : "";
  $("btnWsCancelEdit").classList.remove("hidden");
  $("wsFormName").focus();
}

export async function openWorkspacesModal() {
  resetWorkspaceForm();
  $("workspacesModal").showModal();
  startSessionPolling();
  try {
    await loadWorkspaces();
    renderWorkspaces();
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function saveWorkspace(ev) {
  ev.preventDefault();
  const original = $("wsOriginal").value;
  const sens = $("wsFormSensitive").value;
  const mb = parseFloat($("wsFormMaxMB").value);
  const body = {
    name: $("wsFormName").value.trim(),
    path: $("wsFormPath").value.trim(),
    allowSensitive: sens === "" ? null : sens === "allow",
    maxFileBytes: mb > 0 ? Math.round(mb * 1048576) : 0,
  };
  if (body.allowSensitive === true && !(await uiConfirm("Allow .env files and private keys in this workspace? The AI will be able to read them.", {
    danger: true,
    okLabel: "Allow",
  }))) {
    return;
  }
  try {
    const path = original ? "/workspaces/" + encodeURIComponent(original) : "/workspaces";
    wsState.data = await api(path, { method: original ? "PUT" : "POST", body });
    renderWorkspaceButton();
    renderWorkspaces();
    resetWorkspaceForm();
    setStatus(original ? "workspace updated" : "workspace saved");
  } catch (err) {
    setStatus(err.message, true);
    await uiAlert(err.message, { title: "Workspace" });
  }
}

async function deleteWorkspace(name) {
  if (!(await uiConfirm("Remove “" + name + "” from the list? The folder itself is not deleted.", {
    danger: true,
    okLabel: "Remove",
  }))) return;
  try {
    wsState.data = await api("/workspaces/" + encodeURIComponent(name), { method: "DELETE" });
    renderWorkspaceButton();
    renderWorkspaces();
    if ($("wsOriginal").value === name) resetWorkspaceForm();
    setStatus("workspace removed from the list");
  } catch (err) {
    setStatus(err.message, true);
  }
}

async function switchWorkspace(name) {
  if (wsState.busy) return;
  if (state.dirty && !(await uiConfirm("You have unsaved changes in " + state.currentPath + ". Discard them and switch?", {
    danger: true,
    okLabel: "Discard",
  }))) return;
  wsState.busy = true;
  renderWorkspaces();
  setStatus("switching to " + name + "…");
  try {
    let res;
    try {
      res = await api("/workspaces/" + encodeURIComponent(name) + "/activate", { method: "POST", body: { stopProcesses: false } });
    } catch (err) {
      const running = err.status === 409 && err.data && err.data.runningProcesses;
      if (!running) throw err;
      if (!(await uiConfirm("These background processes are still running: " + running.join(", ") +
        "\n\nStop them and switch to “" + name + "”?", {
        danger: true,
        okLabel: "Stop & switch",
      }))) {
        setStatus("switch cancelled");
        return;
      }
      res = await api("/workspaces/" + encodeURIComponent(name) + "/activate", { method: "POST", body: { stopProcesses: true } });
    }
    // The old workspace's tabs are gone from view.
    searchResults.classList.add("hidden");
    searchResults.innerHTML = "";
    $("uploadDir").value = "";
    if (ctx.getProcLogsName()) ctx.closeProcLogs();
    ctx.clearTabs();
    state.expandedDirs.clear();
    await loadWorkspaces();
    renderWorkspaces();
    await ctx.loadTree();
    if (!$("procPanel").classList.contains("hidden")) await ctx.loadProcesses();
    const stopped = res.stoppedProcesses && res.stoppedProcesses.length
      ? " (stopped: " + res.stoppedProcesses.join(", ") + ")" : "";
    setStatus("workspace: " + res.name + stopped);
    $("workspacesModal").close();
  } catch (err) {
    setStatus(err.message, true);
    await uiAlert(err.message, { title: "Workspace" });
  } finally {
    wsState.busy = false;
    renderWorkspaces();
  }
}

export function bindWorkspaceListeners() {
  $("btnWorkspaces").addEventListener("click", openWorkspacesModal);
  $("btnCloseWorkspaces").addEventListener("click", () => $("workspacesModal").close());
  $("workspacesModal").addEventListener("close", stopSessionPolling);
  $("wsForm").addEventListener("submit", saveWorkspace);
  $("btnWsCancelEdit").addEventListener("click", resetWorkspaceForm);
  $("btnWsUseCurrent").addEventListener("click", () => {
    if (!wsState.data) return;
    $("wsFormPath").value = wsState.data.activeRoot;
    if (!$("wsFormName").value) {
      const parts = wsState.data.activeRoot.split("/").filter(Boolean);
      $("wsFormName").value = parts[parts.length - 1] || "";
    }
  });
}
