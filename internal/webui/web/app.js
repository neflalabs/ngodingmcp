// app.js — Web UI entrypoint: wires shared context across ES modules,
// runs live workspace sync (SSE), settings modal, version display, and bootstrap.

import {
  $,
  editor,
  lineNumbers,
  state,
  api,
  setStatus,
  isMobileViewport,
  setSidebarCollapsed,
  toggleSidebar,
  initSidebar,
  getActiveWorkspace,
  ctx,
} from "./core.js";
import {
  openTabs,
  getTab,
  ensureTab,
  syncCurrentTab,
  snapshotCurrentTab,
  applyTabToEditor,
  resetEditorView,
  clearTabs,
  dropTabs,
  remapTabPaths,
  renderTabs,
  showExternalConflict,
  clearExternalConflict,
  markDirty,
  updateUI,
  bindTabStateListeners,
} from "./tabs.js";
import {
  loadTree,
  scheduleTreeRefresh,
  remapExpandedDirs,
  pruneExpandedDirs,
  setActiveNode,
  newFile,
  newFolder,
  renameCurrent,
  deleteCurrent,
} from "./tree.js";
import {
  updateLineNumbers,
  updateTokenEstimate,
  updateTokenEstimateNow,
  jumpToLine,
  openFile,
  saveFile,
  checkSyntax,
  updateCursor,
  bindEditorListeners,
} from "./editor.js";
import {
  upload,
  scheduleStatsRefresh,
  bindToolsListeners,
} from "./tools.js";
import {
  procLogs,
  loadProcesses,
  startProcessPolling,
  pollProcLogs,
  closeProcLogs,
  bindProcessListeners,
} from "./processes.js";
import {
  loadWorkspaces,
  renderWorkspaces,
  refreshActiveSessions,
  bindWorkspaceListeners,
} from "./workspaces.js";
import { bindLogsListeners, closeLogsStream } from "./logs.js";
import { bindChanges, notifyWorkspaceChangeEvent, resetChanges } from "./changes.js";
import { bindUIDialog, uiAlert, uiConfirm, uiPrompt } from "./dialog.js";

// Wire cross-module callbacks once before any listener or init code runs.
Object.assign(ctx, {
  openFile,
  loadTree,
  scheduleTreeRefresh,
  scheduleStatsRefresh,
  loadProcesses,
  closeProcLogs,
  getProcLogsName: () => procLogs.name,
  setActiveNode,
  jumpToLine,
  updateCursor,
  updateLineNumbers,
  updateTokenEstimate,
  updateTokenEstimateNow,
  markDirty,
  getTab,
  ensureTab,
  syncCurrentTab,
  snapshotCurrentTab,
  applyTabToEditor,
  resetEditorView,
  clearTabs,
  dropTabs,
  remapTabPaths,
  renderTabs,
  showExternalConflict,
  clearExternalConflict,
  updateUI,
  remapExpandedDirs,
  pruneExpandedDirs,
  loadWorkspaces,
  connectWorkspaceEvents,
  resetChanges,
  getOpenTabs: () => openTabs,
});

// --- Live Workspace Sync (SSE) --------------------------------------------

let eventSource = null;

function handleWorkspaceEvent(ev) {
  if (!ev || typeof ev !== "object") return;
  if (ev.op === "hello") {
    if (state.lastSeq > 0 && ev.seq > state.lastSeq) {
      scheduleTreeRefresh();
      scheduleStatsRefresh();
      if (state.currentPath) checkActiveFileAfterEvent("modified", state.currentPath);
    }
    state.lastSeq = Math.max(state.lastSeq, ev.seq || state.lastSeq);
    // Refetch session state after a reconnect in case events were missed.
    refreshActiveSessions();
    return;
  }
  if (ev.op === "sessions") {
    refreshActiveSessions();
    return;
  }
  if (typeof ev.seq === "number") {
    state.lastSeq = Math.max(state.lastSeq, ev.seq);
  }
  scheduleStatsRefresh();

  // Ignore echo of our own just-completed save.
  if (
    ev.op === "write" &&
    ev.path === state.lastSelfWritePath &&
    Date.now() - state.lastSelfWriteAt < 1500
  ) {
    state.lastSelfWritePath = null;
    scheduleTreeRefresh();
    return;
  }

  if (ev.op === "switch") {
    state.expandedDirs.clear();
    clearTabs();
    resetChanges();
    loadWorkspaces()
      .then(() => {
        if ($("workspacesModal").open) renderWorkspaces();
      })
      .catch(() => {});
    scheduleTreeRefresh();
    if (!$("procPanel").classList.contains("hidden")) loadProcesses();
    setStatus("workspace switched externally");
    return;
  }

  if (ev.op === "rename" && ev.from) {
    remapExpandedDirs(ev.from, ev.path);
    remapTabPaths(ev.from, ev.path);
    if (state.currentPath === ev.path) setStatus("renamed externally to " + ev.path);
    notifyWorkspaceChangeEvent(ev);
    scheduleTreeRefresh();
    return;
  }

  if (ev.op === "delete" && ev.path) {
    pruneExpandedDirs(ev.path, true);
    const deletedCurrent =
      state.currentPath === ev.path ||
      (state.currentPath && state.currentPath.startsWith(ev.path + "/"));
    if (deletedCurrent && state.dirty) {
      showExternalConflict(`"${state.currentPath}" was deleted on disk. Save to recreate or discard.`);
      for (let i = openTabs.length - 1; i >= 0; i--) {
        const p = openTabs[i].path;
        if (p !== state.currentPath && (p === ev.path || p.startsWith(ev.path + "/"))) {
          openTabs.splice(i, 1);
        }
      }
      renderTabs();
    } else {
      const removed = state.currentPath;
      dropTabs(ev.path, true);
      if (deletedCurrent) setStatus(`"${removed}" was deleted externally`);
    }
    notifyWorkspaceChangeEvent(ev);
    scheduleTreeRefresh();
    return;
  }

  if (ev.op === "write" && ev.path) {
    const tab = getTab(ev.path);
    if (tab && tab.path !== state.currentPath && tab.content === tab.savedContent) {
      tab.stale = true;
    }
    if (ev.path === state.currentPath) {
      checkActiveFileAfterEvent("modified", ev.path);
    }
  }
  notifyWorkspaceChangeEvent(ev);
  scheduleTreeRefresh();
}

async function checkActiveFileAfterEvent(kind, path) {
  if (!state.currentPath || state.currentPath !== path) return;
  const tab = getTab(path);
  if (state.dirty || (tab && tab.content !== tab.savedContent)) {
    showExternalConflict(`"${path}" was ${kind} on disk while you have unsaved edits.`);
    return;
  }
  try {
    const data = await api("/file?path=" + encodeURIComponent(path));
    if (state.currentPath !== path || state.dirty) return;
    if (data.content === editor.value) return;
    const prevScroll = editor.scrollTop;
    const prevStart = editor.selectionStart;
    const prevEnd = editor.selectionEnd;
    editor.value = data.content;
    const currentTab = getTab(path);
    if (currentTab) {
      currentTab.content = data.content;
      currentTab.savedContent = data.content;
      currentTab.dirty = false;
      currentTab.totalLines = data.totalLines;
      currentTab.size = data.size;
      currentTab.statusText = `${data.totalLines} lines · ${data.size} bytes`;
    }
    clearExternalConflict();
    updateUI();
    const maxPos = editor.value.length;
    editor.setSelectionRange(Math.min(prevStart, maxPos), Math.min(prevEnd, maxPos));
    editor.scrollTop = prevScroll;
    lineNumbers.scrollTop = prevScroll;
    updateCursor();
    setStatus(`synced external update (${data.totalLines} lines)`);
  } catch (err) {
    if (err.status === 404) {
      showExternalConflict(`"${path}" is no longer available on disk.`);
    }
  }
}

function connectWorkspaceEvents() {
  if (typeof EventSource === "undefined") return;
  if (eventSource) {
    eventSource.close();
    eventSource = null;
  }
  state.sseState = "connecting";
  const activeWs = getActiveWorkspace();
  const url = activeWs ? "/api/events?ws=" + encodeURIComponent(activeWs) : "/api/events";
  const es = new EventSource(url);
  eventSource = es;

  es.onopen = () => {
    state.sseState = "connected";
  };

  es.onmessage = (msg) => {
    state.sseState = "connected";
    if (!msg.data) return;
    try {
      handleWorkspaceEvent(JSON.parse(msg.data));
    } catch (_) {
      // Ignore malformed frames.
    }
  };

  es.onerror = () => {
    state.sseState = "reconnecting";
  };
}

// --- Settings Modal -------------------------------------------------------

let settingsClientTokens = [];

function maskClientToken(tok) {
  if (!tok) return "";
  if (tok.length <= 12) return "••••••••";
  return tok.slice(0, 6) + "…" + tok.slice(-4);
}

function generateClientTokenValue() {
  const bytes = new Uint8Array(24);
  crypto.getRandomValues(bytes);
  return Array.from(bytes, (b) => b.toString(16).padStart(2, "0")).join("");
}

function renderClientTokens() {
  const list = $("settingsClientTokensList");
  if (!list) return;
  list.innerHTML = "";
  settingsClientTokens.forEach((ct, idx) => {
    const li = document.createElement("li");
    li.className = "client-token-item";

    const meta = document.createElement("div");
    meta.className = "client-token-meta";
    const lbl = document.createElement("span");
    lbl.className = "client-token-label";
    lbl.textContent = ct.label;
    const mask = document.createElement("span");
    mask.className = "client-token-mask";
    mask.textContent = maskClientToken(ct.token);
    meta.appendChild(lbl);
    meta.appendChild(mask);

    const actions = document.createElement("div");
    actions.className = "client-token-actions";

    const btnEdit = document.createElement("button");
    btnEdit.type = "button";
    btnEdit.className = "ghost";
    btnEdit.textContent = "edit";
    btnEdit.title = "Edit label";
    btnEdit.setAttribute("aria-label", "Edit label " + ct.label);
    btnEdit.addEventListener("click", async () => {
      const next = await uiPrompt("Edit the label for this client token:", ct.label, {
        title: "Client tokens",
        okLabel: "Save",
        placeholder: "Label (e.g. Gemini-Web)",
      });
      if (next === null) return;
      const label = next.trim();
      if (!label) {
        await uiAlert("Please enter a label for the client token.", { title: "Client tokens" });
        return;
      }
      if (label.length > 64) {
        await uiAlert("Label must be at most 64 characters.", { title: "Client tokens" });
        return;
      }
      if (settingsClientTokens.some((other, i) => i !== idx && other.label.toLowerCase() === label.toLowerCase())) {
        await uiAlert("A client token with that label already exists.", { title: "Client tokens" });
        return;
      }
      settingsClientTokens[idx].label = label;
      renderClientTokens();
    });

    const btnCopy = document.createElement("button");
    btnCopy.type = "button";
    btnCopy.className = "ghost";
    btnCopy.textContent = "copy";
    btnCopy.addEventListener("click", async () => {
      try {
        await navigator.clipboard.writeText(ct.token);
        btnCopy.textContent = "copied";
        setTimeout(() => { btnCopy.textContent = "copy"; }, 1200);
      } catch {
        setStatus("copy failed", true);
      }
    });

    const btnDel = document.createElement("button");
    btnDel.type = "button";
    btnDel.className = "ghost danger";
    btnDel.textContent = "×";
    btnDel.title = "Remove token";
    btnDel.setAttribute("aria-label", "Remove token " + ct.label);
    btnDel.addEventListener("click", () => {
      settingsClientTokens.splice(idx, 1);
      renderClientTokens();
    });

    actions.appendChild(btnEdit);
    actions.appendChild(btnCopy);
    actions.appendChild(btnDel);
    li.appendChild(meta);
    li.appendChild(actions);
    list.appendChild(li);
  });
}

function setTokenInputVisible(inputId, btnId, visible) {
  const input = $(inputId);
  const btn = $(btnId);
  if (!input || !btn) return;
  input.type = visible ? "text" : "password";
  btn.setAttribute("aria-pressed", String(visible));
  const label = visible ? "Hide token" : "Show token";
  btn.title = label;
  btn.setAttribute("aria-label", label);
  const use = btn.querySelector("use");
  if (use) use.setAttribute("href", visible ? "#i-eyeOff" : "#i-eye");
}

function setSettingsTokenVisible(visible) {
  setTokenInputVisible("settingsToken", "btnToggleSettingsToken", visible);
}

async function openSettingsModal() {
  try {
    const s = await api("/settings");
    $("settingsAddr").value = s.addr || "";
    $("settingsToken").value = s.token || "";
    setSettingsTokenVisible(false);
    settingsClientTokens = Array.isArray(s.clientTokens)
      ? s.clientTokens.map((ct) => ({ label: ct.label || "", token: ct.token || "" }))
      : [];
    renderClientTokens();
    if ($("settingsNewClientLabel")) $("settingsNewClientLabel").value = "";
    if ($("settingsNewClientToken")) $("settingsNewClientToken").value = "";
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", false);
    $("settingsRun").checked = !!s.runEnabled;
    $("settingsSensitive").checked = !!s.allowSensitive;
    $("settingsDownload").checked = !!s.allowDownload;
    const disabledSet = new Set((s.disableTools || []).map((m) => String(m).toLowerCase()));
    document.querySelectorAll('input[name="settingsDisableTools"]').forEach((el) => {
      el.checked = disabledSet.has(el.value);
    });
    $("settingsPublicURL").value = s.publicUrl || "";
    $("settingsTrustedProxies").value = (s.trustedProxies || []).join(", ");
    $("settingsOAuth").checked = !!s.oauth;
    $("settingsModal").showModal();
  } catch (err) {
    setStatus("settings: " + err.message, true);
  }
}

async function saveSettings() {
  const publicUrl = $("settingsPublicURL").value.trim();
  const trustedProxies = $("settingsTrustedProxies").value
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  const oauth = $("settingsOAuth").checked;
  const addr = $("settingsAddr").value.trim();
  const token = $("settingsToken").value.trim();
  const runEnabled = $("settingsRun").checked;
  const allowSensitive = $("settingsSensitive").checked;
  const allowDownload = $("settingsDownload").checked;
  const disableTools = Array.from(
    document.querySelectorAll('input[name="settingsDisableTools"]:checked'),
    (el) => el.value,
  );
  try {
    await api("/settings", {
      method: "PUT",
      body: { publicUrl, oauth, trustedProxies, addr, token, clientTokens: settingsClientTokens, runEnabled, allowSensitive, allowDownload, disableTools },
    });
    $("settingsModal").close();
    setStatus("settings saved — most changes apply after restart", false);
  } catch (err) {
    setStatus("settings: " + err.message, true);
    await uiAlert("settings: " + err.message, { title: "Settings" });
  }
}

async function restartServer() {
  const ok = await uiConfirm("Restart the NgodingMCP server now? Connections will drop for a few seconds.", {
    title: "Restart server",
    okLabel: "Restart",
  });
  if (!ok) return;
  const btn = $("btnRestartServer");
  const prevLabel = btn ? btn.textContent : "";
  if (btn) {
    btn.disabled = true;
    btn.textContent = "Restarting…";
  }
  setStatus("restarting server…", false);
  try {
    const res = await api("/restart", { method: "POST" });
    $("settingsModal").close();
    const msg = (res.message || "").trim();
    const already = /already scheduled/i.test(msg);
    setStatus(
      already
        ? "restart already scheduled"
        : "restart scheduled — server will be back in a few seconds",
      false,
    );
    await uiAlert(msg || "Restart scheduled. The server will come back in a few seconds.", {
      title: "Restart server",
    });
  } catch (err) {
    const cleanErr = String(err.message || "failed").replace(/`/g, "");
    setStatus("restart failed: " + cleanErr, true);
    await uiAlert("Could not restart server: " + cleanErr, { title: "Restart server" });
  } finally {
    if (btn) {
      btn.disabled = false;
      btn.textContent = prevLabel || "Restart server";
    }
  }
}

// showVersion puts the server version in the status bar; the build time is in
// the tooltip (also on the brand), so a rebuilt binary is easy to recognise.
function showVersion(info) {
  if (!info.version) return;
  const built = info.built ? new Date(info.built).toLocaleString() : "";
  const label = "NgodingMCP " + info.version + (built ? "\nbuilt " + built : "");
  $("appVersion").textContent = info.version;
  $("appVersion").title = label;
  const brand = document.querySelector(".topbar .brand");
  if (brand) brand.title = label;
}

// --- Global Wiring --------------------------------------------------------

initSidebar();
bindUIDialog();
bindTabStateListeners();
bindEditorListeners();
bindToolsListeners();
bindProcessListeners();
bindWorkspaceListeners();
bindLogsListeners();
bindChanges();

$("btnSidebar").addEventListener("click", toggleSidebar);
$("sidebarBackdrop").addEventListener("click", () => setSidebarCollapsed(true, false));
document.addEventListener("keydown", (ev) => {
  if (ev.key === "Escape" && isMobileViewport() && !$("layout").classList.contains("sidebar-collapsed")) {
    setSidebarCollapsed(true, false);
    return;
  }
  if ((ev.ctrlKey || ev.metaKey) && !ev.shiftKey && !ev.altKey && ev.key.toLowerCase() === "b") {
    ev.preventDefault();
    toggleSidebar();
  }
});

if ($("btnExternalReload")) {
  $("btnExternalReload").addEventListener("click", () => {
    if (state.currentPath) {
      openFile(state.currentPath, null, { force: true, preserveScroll: true });
    }
  });
}
if ($("btnExternalDismiss")) {
  $("btnExternalDismiss").addEventListener("click", clearExternalConflict);
}

$("btnSettings").addEventListener("click", openSettingsModal);
$("btnToggleSettingsToken").addEventListener("click", () => {
  setSettingsTokenVisible($("settingsToken").type === "password");
});
if ($("btnToggleNewClientToken")) {
  $("btnToggleNewClientToken").addEventListener("click", () => {
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", $("settingsNewClientToken").type === "password");
  });
}
if ($("btnGenClientToken")) {
  $("btnGenClientToken").addEventListener("click", () => {
    $("settingsNewClientToken").value = generateClientTokenValue();
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", true);
  });
}
if ($("btnAddClientToken")) {
  $("btnAddClientToken").addEventListener("click", async () => {
    const label = $("settingsNewClientLabel").value.trim();
    const token = $("settingsNewClientToken").value.trim();
    if (!label) {
      await uiAlert("Please enter a label for the client token.", { title: "Client tokens" });
      return;
    }
    if (token.length < 32) {
      await uiAlert("Client token must be at least 32 characters (or click Generate).", { title: "Client tokens" });
      return;
    }
    if (settingsClientTokens.some((ct) => ct.label.toLowerCase() === label.toLowerCase())) {
      await uiAlert("A client token with that label already exists.", { title: "Client tokens" });
      return;
    }
    if (settingsClientTokens.some((ct) => ct.token === token)) {
      await uiAlert("That token value is already added.", { title: "Client tokens" });
      return;
    }
    settingsClientTokens.push({ label, token });
    renderClientTokens();
    $("settingsNewClientLabel").value = "";
    $("settingsNewClientToken").value = "";
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", false);
  });
}
$("btnCloseSettings").addEventListener("click", () => $("settingsModal").close());
$("btnRestartServer").addEventListener("click", restartServer);
$("btnCancelSettings").addEventListener("click", () => $("settingsModal").close());
$("btnSaveSettings").addEventListener("click", saveSettings);

$("btnSave").addEventListener("click", saveFile);
$("btnCheckSyntax").addEventListener("click", checkSyntax);
$("btnNewFile").addEventListener("click", newFile);
$("btnNewFolder").addEventListener("click", newFolder);
$("btnRename").addEventListener("click", renameCurrent);
$("btnDelete").addEventListener("click", deleteCurrent);

// Any modal closes when its backdrop (the <dialog> element itself) is clicked,
// mirroring Escape. The process-logs modal has extra cleanup, wired to its
// "close" event in processes.js.
document.querySelectorAll("dialog.modal").forEach((dialog) => {
  dialog.addEventListener("click", (ev) => {
    if (ev.target === dialog) dialog.close();
  });
});

window.addEventListener("beforeunload", (ev) => {
  if (eventSource) eventSource.close();
  closeLogsStream();
  if (state.dirty) {
    ev.preventDefault();
    ev.returnValue = "";
  }
});

function registerServiceWorker() {
  if ("serviceWorker" in navigator) {
    window.addEventListener("load", () => {
      navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => {});
    });
  }
}

(async function init() {
  updateUI();
  connectWorkspaceEvents();
  registerServiceWorker();
  try {
    const info = await api("/info");
    $("rootPath").textContent = info.root;
    $("rootPath").title = info.root;
    showVersion(info);
    if (info.uploadMaxBytes > 0) upload.maxBytes = info.uploadMaxBytes;
    if (info.workspacesEnabled) {
      $("btnWorkspaces").classList.remove("hidden");
      await loadWorkspaces().catch((err) => setStatus(err.message, true));
    }
    if (info.processesEnabled) {
      $("procPanel").classList.remove("hidden");
      await loadProcesses();
      startProcessPolling();
      document.addEventListener("visibilitychange", () => {
        if (!document.hidden) {
          loadProcesses();
          if (procLogs.name) pollProcLogs();
        }
      });
    }
  } catch (err) {
    setStatus(err.message, true);
  }
  await loadTree();
})();
