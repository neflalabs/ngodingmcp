// app.js — Web UI entrypoint: wires shared context across ES modules,
// runs live workspace sync (SSE), settings modal, version display, and bootstrap.

import {
  $,
  editor,
  lineNumbers,
  state,
  api,
  formatBytes,
  copyToClipboard,
  setStatus,
  showToast,
  isMobileViewport,
  setSidebarCollapsed,
  toggleSidebar,
  initSidebar,
  getActiveWorkspace,
  ctx,
} from "./core.js";
import { initYoloUI } from "./yolo.js";
import { initUpdateUI, refreshUpdateStatus, refreshUpdateBackups } from "./updater.js";
import { initTunnelUI, refreshTunnelStatus } from "./tunnel.js";
import { bindShortcuts } from "./shortcuts.js";
import { enhanceSelect, enhanceToggle, enhanceChecklistGroup } from "./components/index.js";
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
  refreshImagePreviewIfPath,
  refreshMarkdownAssetsIfPath,
  bindTabStateListeners,
  closeTab,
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
  updateLineNumbersDebounced,
  updateTokenEstimate,
  updateTokenEstimateNow,
  jumpToLine,
  openFile,
  saveFile,
  updateCursor,
  bindEditorListeners,
} from "./editor.js";
import {
  upload,
  loadStats,
  scheduleStatsRefresh,
  refreshActiveSearchIfVisible,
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
  wsState,
  loadWorkspaces,
  renderWorkspaces,
  renderWorkspaceButton,
  refreshActiveSessions,
  isWorkspaceSettingsOpen,
  startSessionPolling,
  stopSessionPolling,
  openWorkspacesModal,
  openWorkspaceDropdown,
  closeWorkspaceDropdown,
  bindWorkspaceListeners,
} from "./workspaces.js";
import { bindLogsListeners, closeLogsStream, openLogsLens } from "./logs.js";
import { bindHandoffListeners, loadHandoff } from "./handoff.js";
import { bindChanges, notifyWorkspaceChangeEvent, resetChanges, openHubModal, jumpToMcpFileDiff } from "./changes.js";
import { bindUIDialog, uiAlert, uiConfirm, uiPrompt } from "./dialog.js";

// Wire cross-module callbacks once before any listener or init code runs.
Object.assign(ctx, {
  openFile,
  loadTree,
  scheduleTreeRefresh,
  loadStats,
  isStatsTabOpen: () => Boolean(isWorkspaceSettingsOpen() && wsState.tab === "stats"),
  openWorkspacesModal,
  openWorkspaceDropdown,
  closeWorkspaceDropdown,
  openSettingsTab: async (tabName) => {
    if (!$("settingsModal").open) await openSettingsModal();
    switchSettingsTab(tabName, true);
  },
  isWorkspaceSettingsOpen,
  scheduleStatsRefresh,
  loadProcesses,
  closeProcLogs,
  getProcLogsName: () => procLogs.name,
  setActiveNode,
  jumpToLine,
  updateCursor,
  updateLineNumbers,
  updateLineNumbersDebounced,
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
  refreshWorkspaces: async () => {
    await loadWorkspaces();
    if (isWorkspaceSettingsOpen()) renderWorkspaces();
  },
  connectWorkspaceEvents,
  resetChanges,
  openHubModal,
  jumpToMcpFileDiff,
  openLogsLens,
  loadHandoff,
  closeLogsStream,
  getOpenTabs: () => openTabs,
});

// --- Live Workspace Sync (SSE) --------------------------------------------

let eventSource = null;

let lastExternalToastAt = 0;
function notifyExternalToast(msg) {
  const now = Date.now();
  if (now - lastExternalToastAt < 1500) return;
  lastExternalToastAt = now;
  showToast(msg, "info", 2200);
}

function handleWorkspaceEvent(ev) {
  if (!ev || typeof ev !== "object") return;
  if (ev.op === "hello") {
    const serverSeq = Number(ev.seq) || 0;
    const reset = state.lastSeq > 0 && serverSeq < state.lastSeq;
    const missed = state.lastSeq > 0 && serverSeq > state.lastSeq;
    if (reset || missed) {
      scheduleTreeRefresh();
      scheduleStatsRefresh();
      refreshActiveSearchIfVisible();
      notifyWorkspaceChangeEvent({ op: "git" });
      notifyWorkspaceChangeEvent({ op: "handoff" });
      if (state.currentPath) {
        if (!refreshImagePreviewIfPath(state.currentPath, serverSeq || Date.now())) {
          checkActiveFileAfterEvent("modified", state.currentPath);
        }
      }
    }
    state.lastSeq = serverSeq || state.lastSeq;
    // Refetch session state after a reconnect in case events were missed.
    refreshActiveSessions();
    return;
  }
  if (ev.op === "sessions") {
    refreshActiveSessions();
    return;
  }
  if (ev.op === "handoff") {
    notifyWorkspaceChangeEvent(ev);
    return;
  }
  if (typeof ev.seq === "number") {
    state.lastSeq = Math.max(state.lastSeq, ev.seq);
  }
  scheduleStatsRefresh();

  // Ignore external-conflict echo of our own just-completed save, but still
  // refresh tree and History & Logs.
  if (
    ev.op === "write" &&
    ev.path === state.lastSelfWritePath &&
    Date.now() - state.lastSelfWriteAt < 1500
  ) {
    state.lastSelfWritePath = null;
    notifyWorkspaceChangeEvent(ev);
    scheduleTreeRefresh();
    return;
  }

  if (ev.op === "switch") {
    state.expandedDirs.clear();
    clearTabs();
    resetChanges();
    if (procLogs.name) closeProcLogs();
    loadWorkspaces()
      .then(() => {
        if (isWorkspaceSettingsOpen()) renderWorkspaces();
      })
      .catch(() => {});
    scheduleTreeRefresh();
    if (!$("procPanel").classList.contains("hidden")) loadProcesses();
    setStatus("workspace switched externally");
    notifyExternalToast("Workspace switched externally");
    return;
  }

  if (ev.op === "git") {
    notifyWorkspaceChangeEvent(ev);
    return;
  }

  if ((ev.op === "rename" || ev.op === "move") && ev.from) {
    remapExpandedDirs(ev.from, ev.path);
    remapTabPaths(ev.from, ev.path);
    if (state.currentPath === ev.path) {
      const msg = (ev.op === "move" ? "moved" : "renamed") + " externally to " + ev.path;
      setStatus(msg);
      notifyExternalToast("File " + msg);
    }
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
      if (deletedCurrent) {
        setStatus(`"${removed}" was deleted externally`);
        notifyExternalToast(`Deleted externally: ${removed}`);
      }
    }
    notifyWorkspaceChangeEvent(ev);
    scheduleTreeRefresh();
    return;
  }

  if (ev.op === "write" && ev.path) {
    const bust = ev.seq || Date.now();
    refreshMarkdownAssetsIfPath(ev.path, bust);
    const tab = getTab(ev.path);
    if (tab && tab.path !== state.currentPath && tab.content === tab.savedContent) {
      tab.stale = true;
    }
    if (ev.path === state.currentPath && !refreshImagePreviewIfPath(ev.path, bust)) {
      checkActiveFileAfterEvent("modified", ev.path);
    }
  }
  notifyWorkspaceChangeEvent(ev);
  scheduleTreeRefresh();
  refreshActiveSearchIfVisible();
}

let activeFileCheckSeq = 0;

async function checkActiveFileAfterEvent(kind, path) {
  if (!state.currentPath || state.currentPath !== path) return;
  const tab = getTab(path);
  if (state.dirty || (tab && tab.content !== tab.savedContent)) {
    showExternalConflict(`"${path}" was ${kind} on disk while you have unsaved edits.`);
    return;
  }
  const seq = ++activeFileCheckSeq;
  try {
    const data = await api("/file?path=" + encodeURIComponent(path));
    if (seq !== activeFileCheckSeq) return;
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
    notifyExternalToast(`Synced: ${path}`);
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

  let lastAuthProbe = 0;
  es.onerror = () => {
    if (typeof navigator !== "undefined" && navigator.onLine === false) {
      state.sseState = "offline";
      return;
    }
    state.sseState = "reconnecting";
    const now = Date.now();
    if (now - lastAuthProbe > 10000) {
      lastAuthProbe = now;
      fetch("/api/info", { credentials: "same-origin" })
        .then((res) => {
          if (res.status === 401) window.location.assign("/login");
        })
        .catch(() => {});
    }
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
      updateSettingsDirtyUI();
    });

    const btnCopy = document.createElement("button");
    btnCopy.type = "button";
    btnCopy.className = "ghost";
    btnCopy.textContent = "copy";
    btnCopy.addEventListener("click", async () => {
      try {
        let tokenToCopy = ct.token;
        if (tokenToCopy === MASKED_TOKEN) {
          const res = await api("/settings/reveal-client-token", {
            method: "POST",
            body: { label: ct.label },
          });
          if (!res || typeof res.token !== "string" || !res.token) {
            throw new Error("empty token response");
          }
          tokenToCopy = res.token;
        }
        await copyToClipboard(tokenToCopy);
        btnCopy.textContent = "copied";
        setTimeout(() => { btnCopy.textContent = "copy"; }, 1200);
      } catch (err) {
        setStatus(err && err.message ? "copy failed: " + err.message : "copy failed", true);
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
      updateSettingsDirtyUI();
    });

    actions.appendChild(btnEdit);
    actions.appendChild(btnCopy);
    actions.appendChild(btnDel);
    li.appendChild(meta);
    li.appendChild(actions);
    list.appendChild(li);
  });
  updateSettingsDirtyUI();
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

let settingsInitialTier = "ops";
let settingsPreviewTier = "ops";
let settingsInitialAllow = [];
let settingsPreviewAllow = [];
let settingsInitialDeny = [];
let settingsPreviewDeny = [];

const TIER_UI_INFO = {
  read: "Read-only: inspect files, git status, and logs.",
  build: "Build, test, and install packages. Server & Docker locked.",
  ops: "Run containers, dev servers, and restart processes.",
};

function setSettingsPhoneDetail(open) {
  const modal = $("settingsModal");
  if (!modal) return;
  const isPhone = typeof window !== "undefined" && window.matchMedia && window.matchMedia("(max-width: 640px)").matches;
  modal.classList.toggle("settings-phone-detail", Boolean(open && isPhone));
  const titleEl = $("settingsModalTitle");
  if (titleEl) {
    if (open && isPhone) {
      const activeBtn = document.querySelector(".settings-tab.is-active");
      const activeTitle = activeBtn?.dataset?.settingsTitle?.trim();
      const activeLbl = activeBtn?.querySelector(".settings-tab-label");
      titleEl.textContent = activeTitle || (activeLbl ? activeLbl.textContent.trim() : "Settings");
    } else {
      titleEl.textContent = "Settings";
    }
  }
}

function switchSettingsTab(tabName, fromUserClick) {
  document.querySelectorAll(".settings-tab").forEach((btn) => {
    const active = btn.dataset.settingsTab === tabName;
    btn.classList.toggle("is-active", active);
    btn.setAttribute("aria-selected", String(active));
    btn.setAttribute("tabindex", active ? "0" : "-1");
    if (active && typeof btn.scrollIntoView === "function") {
      btn.scrollIntoView({ inline: "nearest", block: "nearest" });
    }
  });
  document.querySelectorAll(".settings-panel").forEach((panel) => {
    const active = panel.dataset.settingsPanel === tabName;
    panel.classList.toggle("is-active", active);
    panel.hidden = !active;
  });
  const footer = document.querySelector("#settingsModal .settings-footer");
  if (footer) footer.classList.toggle("hidden", tabName === "workspaces");
  if (fromUserClick) {
    setSettingsPhoneDetail(true);
  }
  if (tabName === "updates") {
    refreshUpdateBackups();
  }
  if (tabName === "workspaces") {
    startSessionPolling();
    loadWorkspaces().then(() => renderWorkspaces()).catch((err) => setStatus(err.message, true));
  } else {
    stopSessionPolling();
  }
}

function arraysEqual(a, b) {
  if (a.length !== b.length) return false;
  for (let i = 0; i < a.length; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function renderTierPreview() {
  const summary = TIER_UI_INFO[settingsPreviewTier] || TIER_UI_INFO.ops;
  document.querySelectorAll(".tier-seg-btn").forEach((btn) => {
    const active = btn.dataset.tier === settingsPreviewTier;
    btn.classList.toggle("is-active", active);
    btn.setAttribute("aria-checked", String(active));
  });
  if ($("tierSummaryText")) $("tierSummaryText").textContent = summary;
  if ($("tierRestartBadge")) {
    const dirty =
      settingsPreviewTier !== settingsInitialTier ||
      !arraysEqual(settingsPreviewAllow, settingsInitialAllow) ||
      !arraysEqual(settingsPreviewDeny, settingsInitialDeny);
    $("tierRestartBadge").classList.toggle("hidden", !dirty);
  }
  updateSettingsDirtyUI();
}

function renderRuleList(listId, items, isDeny) {
  const ul = $(listId);
  if (!ul) return;
  ul.textContent = "";
  if (!items.length) {
    const empty = document.createElement("li");
    empty.className = "rule-empty";
    empty.textContent = isDeny ? "No blocked rules" : "No extra rules";
    ul.appendChild(empty);
    return;
  }
  items.forEach((rule, idx) => {
    const li = document.createElement("li");
    li.className = "rule-chip" + (isDeny ? " is-deny" : "");
    const span = document.createElement("span");
    span.textContent = rule;
    span.title = rule;
    const btn = document.createElement("button");
    btn.type = "button";
    btn.textContent = "×";
    btn.title = "Remove " + rule;
    btn.setAttribute("aria-label", "Remove " + rule);
    btn.addEventListener("click", () => {
      items.splice(idx, 1);
      renderRuleList(listId, items, isDeny);
      renderTierPreview();
    });
    li.append(span, btn);
    ul.appendChild(li);
  });
}

function addPreviewRule(inputId, listId, items, isDeny) {
  const input = $(inputId);
  if (!input) return;
  const val = input.value.trim();
  if (!val) return;
  if (!items.includes(val)) {
    items.push(val);
    renderRuleList(listId, items, isDeny);
    renderTierPreview();
  }
  input.value = "";
}

function filterSettingsTabs() {
  const searchInput = $("settingsSearch");
  const q = searchInput ? searchInput.value.trim().toLowerCase() : "";
  let shown = 0;
  document.querySelectorAll(".settings-tab").forEach((btn) => {
    if (btn.id === "settingsTabWorkspaces" && btn.dataset.wsHidden === "1") {
      btn.classList.add("hidden");
      return;
    }
    const labelText = btn.dataset.settingsTitle || btn.querySelector(".settings-tab-label")?.textContent || "";
    const hay = (labelText + " " + (btn.dataset.settingsKeywords || "")).toLowerCase();
    const match = !q || hay.includes(q);
    btn.classList.toggle("hidden", !match);
    if (match) shown++;
  });
  const emptyEl = $("settingsSearchEmpty");
  if (emptyEl) emptyEl.classList.toggle("hidden", shown > 0);
}

function bindSettingsUI() {
  document.querySelectorAll(".settings-tab").forEach((btn) => {
    btn.addEventListener("click", () => switchSettingsTab(btn.dataset.settingsTab, true));
  });
  const btnBack = $("btnSettingsBack");
  if (btnBack) {
    btnBack.addEventListener("click", () => setSettingsPhoneDetail(false));
  }
  const searchInput = $("settingsSearch");
  if (searchInput) {
    searchInput.addEventListener("input", filterSettingsTabs);
  }
  const flashbangToggle = $("settingsLoginFlashbang");
  if (flashbangToggle) {
    flashbangToggle.addEventListener("change", () => {
      try {
        localStorage.setItem("ngodingmcp-login-flashbang", flashbangToggle.checked ? "1" : "0");
      } catch (_) {
        // Ignore storage errors (e.g. private browsing restrictions).
      }
    });
  }
  if (typeof window !== "undefined") {
    window.addEventListener("resize", () => {
      if (!window.matchMedia || !window.matchMedia("(max-width: 640px)").matches) {
        setSettingsPhoneDetail(false);
      }
    });
  }
  document.querySelectorAll(".tier-seg-btn").forEach((btn) => {
    btn.addEventListener("click", () => {
      settingsPreviewTier = btn.dataset.tier;
      renderTierPreview();
    });
  });
  if ($("btnAddCustomAllow")) {
    $("btnAddCustomAllow").addEventListener("click", () =>
      addPreviewRule("customAllowInput", "customAllowList", settingsPreviewAllow, false),
    );
  }
  if ($("customAllowInput")) {
    $("customAllowInput").addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        addPreviewRule("customAllowInput", "customAllowList", settingsPreviewAllow, false);
      }
    });
  }
  if ($("btnAddCustomDeny")) {
    $("btnAddCustomDeny").addEventListener("click", () =>
      addPreviewRule("customDenyInput", "customDenyList", settingsPreviewDeny, true),
    );
  }
  if ($("customDenyInput")) {
    $("customDenyInput").addEventListener("keydown", (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        addPreviewRule("customDenyInput", "customDenyList", settingsPreviewDeny, true);
      }
    });
  }
  const settingsModal = $("settingsModal");
  if (settingsModal) {
    const onDirtyInput = (ev) => {
      if (
        ev.target &&
        (ev.target.id === "settingsAutoUpdateCheck" || ev.target.id === "settingsLoginFlashbang")
      ) {
        return;
      }
      updateSettingsDirtyUI();
    };
    settingsModal.addEventListener("input", onDirtyInput);
    settingsModal.addEventListener("change", onDirtyInput);
    settingsModal.addEventListener("cancel", (ev) => {
      ev.preventDefault();
      requestCloseSettings();
    });
  }
}

const MASKED_TOKEN = "••••••••";
let settingsInitialSnapshot = "";
let settingsDirtyModalPending = false;

function getSettingsSnapshot() {
  const disableTools = Array.from(
    document.querySelectorAll('input[name="settingsDisableTools"]:checked'),
    (el) => el.value,
  ).sort();
  const trustedProxies = ($("settingsTrustedProxies")?.value || "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  return JSON.stringify({
    addr: $("settingsAddr")?.value.trim() || "",
    clientTokens: settingsClientTokens.map((ct) => ({
      label: ct.label || "",
      token: ct.token || "",
    })),
    newClientLabel: $("settingsNewClientLabel")?.value.trim() || "",
    newClientToken: $("settingsNewClientToken")?.value.trim() || "",
    runEnabled: $("settingsRun") ? !!$("settingsRun").checked : false,
    runTier: settingsPreviewTier,
    runCustomAllow: [...settingsPreviewAllow],
    customAllowDraft: $("customAllowInput")?.value.trim() || "",
    runCustomDeny: [...settingsPreviewDeny],
    customDenyDraft: $("customDenyInput")?.value.trim() || "",
    allowSensitive: $("settingsSensitive") ? !!$("settingsSensitive").checked : false,
    lockScripts: $("settingsLockScripts") ? !!$("settingsLockScripts").checked : false,
    allowDownload: $("settingsDownload") ? !!$("settingsDownload").checked : false,
    disableTools,
    rtk: {
      enabled: $("settingsRTKEnabled") ? !!$("settingsRTKEnabled").checked : true,
      mode: $("settingsRTKMode") ? $("settingsRTKMode").value : "balanced",
      headLines: $("settingsRTKHeadLines") ? Number($("settingsRTKHeadLines").value) || 40 : 40,
      tailLines: $("settingsRTKTailLines") ? Number($("settingsRTKTailLines").value) || 40 : 40,
      applyToProcess: $("settingsRTKProcess") ? !!$("settingsRTKProcess").checked : false,
    },
    publicUrl: $("settingsPublicURL")?.value.trim() || "",
    trustedProxies,
    oauth: $("settingsOAuth") ? !!$("settingsOAuth").checked : false,
  });
}

function isSettingsDirty() {
  return Boolean(
    $("settingsModal")?.open &&
      settingsInitialSnapshot &&
      getSettingsSnapshot() !== settingsInitialSnapshot,
  );
}

function updateSettingsDirtyUI() {
  const dirty = isSettingsDirty();
  const badge = $("settingsDirtyBadge");
  if (badge) badge.classList.toggle("hidden", !dirty);

  const tabDirty = { general: false, commands: false, tools: false, network: false };
  if (dirty && settingsInitialSnapshot) {
    try {
      const cur = JSON.parse(getSettingsSnapshot());
      const init = JSON.parse(settingsInitialSnapshot);
      tabDirty.general =
        JSON.stringify(cur.clientTokens) !== JSON.stringify(init.clientTokens) ||
        cur.newClientLabel !== init.newClientLabel ||
        cur.newClientToken !== init.newClientToken;
      tabDirty.commands =
        cur.runEnabled !== init.runEnabled ||
        cur.runTier !== init.runTier ||
        JSON.stringify(cur.runCustomAllow) !== JSON.stringify(init.runCustomAllow) ||
        cur.customAllowDraft !== init.customAllowDraft ||
        JSON.stringify(cur.runCustomDeny) !== JSON.stringify(init.runCustomDeny) ||
        cur.customDenyDraft !== init.customDenyDraft;
      tabDirty.tools =
        cur.allowSensitive !== init.allowSensitive ||
        cur.lockScripts !== init.lockScripts ||
        cur.allowDownload !== init.allowDownload ||
        JSON.stringify(cur.disableTools) !== JSON.stringify(init.disableTools) ||
        JSON.stringify(cur.rtk) !== JSON.stringify(init.rtk);
      tabDirty.network =
        cur.addr !== init.addr ||
        cur.publicUrl !== init.publicUrl ||
        JSON.stringify(cur.trustedProxies) !== JSON.stringify(init.trustedProxies) ||
        cur.oauth !== init.oauth;
    } catch (_) {
      // Ignore snapshot parse issues; global dirty badge still reflects state.
    }
  }
  document.querySelectorAll("[data-settings-dot]").forEach((dot) => {
    const key = dot.dataset.settingsDot;
    dot.classList.toggle("hidden", !tabDirty[key]);
  });
}

async function requestCloseSettings() {
  const modal = $("settingsModal");
  if (!modal || !modal.open || settingsDirtyModalPending) return;
  if (isSettingsDirty()) {
    settingsDirtyModalPending = true;
    try {
      const ok = await uiConfirm("Discard unsaved settings changes?", {
        title: "Unsaved changes",
        okLabel: "Discard",
        danger: true,
      });
      if (!ok) return;
    } finally {
      settingsDirtyModalPending = false;
    }
  }
  settingsInitialSnapshot = "";
  setSettingsPhoneDetail(false);
  updateSettingsDirtyUI();
  modal.close();
}

let settingsOpening = false;

async function openSettingsModal() {
  if (settingsOpening || $("settingsModal").open) return;
  settingsOpening = true;
  try {
    const s = await api("/settings");
    $("settingsAddr").value = s.addr || "";
    updateAdminPasswordUI(!!s.hasAdminPassword);
    if ($("settingsCurrentPassword")) $("settingsCurrentPassword").value = "";
    if ($("settingsNewPassword")) $("settingsNewPassword").value = "";
    if ($("settingsNewPasswordConfirm")) $("settingsNewPasswordConfirm").value = "";
    settingsClientTokens = Array.isArray(s.clientTokens)
      ? s.clientTokens.map((ct) => ({ label: ct.label || "", token: ct.token || "" }))
      : [];
    renderClientTokens();
    if ($("settingsNewClientLabel")) $("settingsNewClientLabel").value = "";
    if ($("settingsNewClientToken")) $("settingsNewClientToken").value = "";
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", false);
    $("settingsRun").checked = !!s.runEnabled;
    if ($("settingsLoginFlashbang")) {
      try {
        $("settingsLoginFlashbang").checked = localStorage.getItem("ngodingmcp-login-flashbang") !== "0";
      } catch (_) {
        $("settingsLoginFlashbang").checked = true;
      }
    }
    $("settingsSensitive").checked = !!s.allowSensitive;
    if ($("settingsLockScripts")) $("settingsLockScripts").checked = !!s.lockScripts;
    $("settingsDownload").checked = !!s.allowDownload;
    const disabledSet = new Set((s.disableTools || []).map((m) => String(m).toLowerCase()));
    document.querySelectorAll('input[name="settingsDisableTools"]').forEach((el) => {
      el.checked = disabledSet.has(el.value);
    });
    const rtk = s.rtk || {};
    if ($("settingsRTKEnabled")) $("settingsRTKEnabled").checked = rtk.enabled !== false;
    if ($("settingsRTKMode")) {
      const m = String(rtk.mode || "balanced").toLowerCase();
      $("settingsRTKMode").value = ["conservative", "balanced", "aggressive"].includes(m) ? m : "balanced";
    }
    if ($("settingsRTKHeadLines")) $("settingsRTKHeadLines").value = rtk.headLines || 40;
    if ($("settingsRTKTailLines")) $("settingsRTKTailLines").value = rtk.tailLines || 40;
    if ($("settingsRTKProcess")) $("settingsRTKProcess").checked = !!rtk.applyToProcess;
    if ($("settingsRTKStats")) {
      const st = s.rtkStats || {};
      if (st.compactedCalls > 0 && st.rawBytes > 0) {
        const pct = Math.round((st.savedBytes / st.rawBytes) * 100);
        $("settingsRTKStats").textContent =
          `Savings: ${st.compactedCalls}/${st.calls} calls compacted, saved ${formatBytes(st.savedBytes)} (${pct}%)`;
      } else {
        $("settingsRTKStats").textContent = "Savings: no compacted calls yet";
      }
    }
    $("settingsPublicURL").value = s.publicUrl || "";
    $("settingsTrustedProxies").value = (s.trustedProxies || []).join(", ");
    $("settingsOAuth").checked = !!s.oauth;
    const savedTier = ["read", "build", "ops"].includes(String(s.runTier || "").toLowerCase())
      ? String(s.runTier).toLowerCase()
      : "ops";
    settingsInitialTier = savedTier;
    settingsPreviewTier = savedTier;
    settingsInitialAllow = Array.isArray(s.runCustomAllow) ? [...s.runCustomAllow] : [];
    settingsPreviewAllow = [...settingsInitialAllow];
    settingsInitialDeny = Array.isArray(s.runCustomDeny) ? [...s.runCustomDeny] : [];
    settingsPreviewDeny = [...settingsInitialDeny];
    if ($("tierLockedBadge")) {
      $("tierLockedBadge").classList.toggle("hidden", !s.runTierLocked);
    }
    if ($("tierOverriddenBadge")) {
      $("tierOverriddenBadge").classList.toggle("hidden", !s.runOverriddenByAllowlist);
    }
    renderTierPreview();
    renderRuleList("customAllowList", settingsPreviewAllow, false);
    renderRuleList("customDenyList", settingsPreviewDeny, true);
    syncSettingsComponents();
    switchSettingsTab("general");
    setSettingsPhoneDetail(false);
    if ($("settingsSearch")) $("settingsSearch").value = "";
    filterSettingsTabs();
    settingsInitialSnapshot = getSettingsSnapshot();
    $("settingsModal").showModal();
    updateSettingsDirtyUI();
    refreshTunnelStatus();
  } catch (err) {
    setStatus("settings: " + err.message, true);
  } finally {
    settingsOpening = false;
  }
}

async function saveSettings() {
  const pendingTok = $("settingsNewClientToken") ? $("settingsNewClientToken").value.trim() : "";
  if (pendingTok) {
    setStatus('Click "Add token" or clear the token field.', true);
    return;
  }
  const pendingAllow = $("customAllowInput") ? $("customAllowInput").value.trim() : "";
  if (pendingAllow) {
    setStatus('Click "Add" or clear the allow rule field.', true);
    return;
  }
  const pendingDeny = $("customDenyInput") ? $("customDenyInput").value.trim() : "";
  if (pendingDeny) {
    setStatus('Click "Add" or clear the block rule field.', true);
    return;
  }
  const publicUrl = $("settingsPublicURL").value.trim();
  const trustedProxies = $("settingsTrustedProxies").value
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  const oauth = $("settingsOAuth").checked;
  const addr = $("settingsAddr").value.trim();
  if ($("settingsLoginFlashbang")) {
    try {
      localStorage.setItem("ngodingmcp-login-flashbang", $("settingsLoginFlashbang").checked ? "1" : "0");
    } catch (_) {
      // Ignore storage errors (e.g. private browsing restrictions).
    }
  }
  const runEnabled = $("settingsRun").checked;
  const allowSensitive = $("settingsSensitive").checked;
  const lockScripts = $("settingsLockScripts") ? $("settingsLockScripts").checked : false;
  const allowDownload = $("settingsDownload").checked;
  const disableTools = Array.from(
    document.querySelectorAll('input[name="settingsDisableTools"]:checked'),
    (el) => el.value,
  );
  const rtk = {
    enabled: $("settingsRTKEnabled") ? $("settingsRTKEnabled").checked : true,
    mode: $("settingsRTKMode") ? $("settingsRTKMode").value : "balanced",
    headLines: $("settingsRTKHeadLines") ? Number($("settingsRTKHeadLines").value) || 40 : 40,
    tailLines: $("settingsRTKTailLines") ? Number($("settingsRTKTailLines").value) || 40 : 40,
    applyToProcess: $("settingsRTKProcess") ? $("settingsRTKProcess").checked : false,
  };
  try {
    await api("/settings", {
      method: "PUT",
      body: {
        publicUrl,
        oauth,
        trustedProxies,
        addr,
        clientTokens: settingsClientTokens,
        runEnabled,
        runTier: settingsPreviewTier,
        runCustomAllow: settingsPreviewAllow,
        runCustomDeny: settingsPreviewDeny,
        allowSensitive,
        lockScripts,
        allowDownload,
        disableTools,
        rtk,
      },
    });
    settingsInitialSnapshot = getSettingsSnapshot();
    updateSettingsDirtyUI();
    $("settingsModal").close();
    setStatus("Settings saved — restart to apply", false);
  } catch (err) {
    setStatus("settings: " + err.message, true);
    await uiAlert("settings: " + err.message, { title: "Settings" });
  }
}

async function restartServer() {
  const ok = await uiConfirm("Restart server? Connections will drop briefly.", {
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
bindHandoffListeners();
bindSettingsUI();
bindShortcuts({ openTabs, openFile, closeTab });

$("btnSidebar").addEventListener("click", toggleSidebar);
$("sidebarBackdrop").addEventListener("click", () => setSidebarCollapsed(true, false));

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
if ($("btnToggleNewClientToken")) {
  $("btnToggleNewClientToken").addEventListener("click", () => {
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", $("settingsNewClientToken").type === "password");
  });
}
function updateAdminPasswordUI(hasAdminPassword) {
  const badge = $("settingsAdminPasswordStatus");
  if (badge) badge.textContent = hasAdminPassword ? "Active" : "Not set";
}

if ($("btnSaveAdminPassword")) {
  $("btnSaveAdminPassword").addEventListener("click", async () => {
    const currentPassword = $("settingsCurrentPassword")?.value || "";
    const newPassword = $("settingsNewPassword")?.value || "";
    const confirmPassword = $("settingsNewPasswordConfirm")?.value || "";
    if ([...newPassword].length < 8 || [...newPassword].length > 128) {
      await uiAlert("New password must be between 8 and 128 characters.", { title: "Admin password" });
      return;
    }
    if (newPassword !== confirmPassword) {
      await uiAlert("Password confirmation does not match.", { title: "Admin password" });
      return;
    }
    const btn = $("btnSaveAdminPassword");
    btn.disabled = true;
    try {
      const res = await api("/settings/password", {
        method: "POST",
        body: JSON.stringify({ currentPassword, newPassword }),
        redirectOn401: false,
      });
      if ($("settingsCurrentPassword")) $("settingsCurrentPassword").value = "";
      if ($("settingsNewPassword")) $("settingsNewPassword").value = "";
      if ($("settingsNewPasswordConfirm")) $("settingsNewPasswordConfirm").value = "";
      updateAdminPasswordUI(!!res.hasAdminPassword);
      setStatus("Admin password updated");
    } catch (err) {
      await uiAlert(err.message || "Failed to update admin password.", { title: "Admin password" });
    } finally {
      btn.disabled = false;
    }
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
      await uiAlert("Label is required.", { title: "Client tokens" });
      return;
    }
    if (token.length < 32) {
      await uiAlert("Token must be at least 32 characters.", { title: "Client tokens" });
      return;
    }
    if (settingsClientTokens.some((ct) => ct.label.toLowerCase() === label.toLowerCase())) {
      await uiAlert("Label already exists.", { title: "Client tokens" });
      return;
    }
    if (settingsClientTokens.some((ct) => ct.token === token)) {
      await uiAlert("Token already exists.", { title: "Client tokens" });
      return;
    }
    settingsClientTokens.push({ label, token });
    renderClientTokens();
    updateSettingsDirtyUI();
    $("settingsNewClientLabel").value = "";
    $("settingsNewClientToken").value = "";
    setTokenInputVisible("settingsNewClientToken", "btnToggleNewClientToken", false);
  });
}
$("btnCloseSettings").addEventListener("click", requestCloseSettings);
$("btnRestartServer").addEventListener("click", restartServer);
$("btnCancelSettings").addEventListener("click", requestCloseSettings);
$("btnSaveSettings").addEventListener("click", saveSettings);

let selectedBackupMode = "full";
const backupModeToggle = $("backupExportModeToggle");
if (backupModeToggle) {
  const modeButtons = backupModeToggle.querySelectorAll("[data-backup-mode]");
  modeButtons.forEach((btn) => {
    btn.addEventListener("click", () => {
      selectedBackupMode = btn.getAttribute("data-backup-mode") || "full";
      modeButtons.forEach((b) => {
        const active = b === btn;
        b.classList.toggle("is-active", active);
        b.setAttribute("aria-checked", active ? "true" : "false");
      });
    });
  });
}

const btnExportBundle = $("btnExportConfigBundle");
if (btnExportBundle) {
  btnExportBundle.addEventListener("click", async () => {
    const mode = selectedBackupMode || "full";
    const modeLabel = mode === "full" ? "full snapshot" : "portable config";
    const ok = await uiConfirm(
      "Contains tokens, OAuth keys, and env secrets. Export " + modeLabel + "?",
      { title: "Export backup", okLabel: "Export" }
    );
    if (!ok) return;
    const statusEl = $("configBundleStatus");
    const setBundleStatus = (msg) => {
      if (!statusEl) return;
      statusEl.textContent = msg;
      statusEl.classList.remove("hidden");
    };
    btnExportBundle.disabled = true;
    setBundleStatus("Generating " + modeLabel + "…");
    try {
      const res = await fetch("/api/config/export?mode=" + encodeURIComponent(mode), {
        method: "POST",
        credentials: "same-origin",
      });
      if (res.status === 401) {
        location.href = "/login";
        return;
      }
      if (!res.ok) {
        let detail = res.statusText || ("HTTP " + res.status);
        try {
          const data = await res.json();
          if (data && data.error) detail = data.error;
        } catch {}
        throw new Error(detail);
      }
      const disp = res.headers.get("Content-Disposition") || "";
      const match = disp.match(/filename="([^"]+)"/);
      const filename = match ? match[1] : ("ngodingmcp-backup-" + mode + ".tar.gz");
      const blob = await res.blob();
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = filename;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      setBundleStatus("Exported " + filename);
    } catch (err) {
      setBundleStatus("Export failed: " + err.message);
      await uiAlert("Export failed: " + err.message, { title: "Backup" });
    } finally {
      btnExportBundle.disabled = false;
    }
  });
}

const btnImportBundle = $("btnImportConfigBundle");
const backupInspectInput = $("backupInspectInput");
const backupRestoreModal = $("backupRestoreModal");
let pendingRestoreFile = null;
let pendingRestoreCanFull = false;
let selectedRestoreMode = "portable";

function syncRestoreModeUI() {
  const hint = $("backupRestoreModeHint");
  const opts = $("backupRestoreOptions");
  const cliBox = $("backupRestoreCLIBox");
  const submitBtn = $("btnBackupRestoreSubmit");
  const modeBtns = document.querySelectorAll("#backupRestoreModeToggle [data-restore-mode]");
  modeBtns.forEach((b) => {
    const m = b.getAttribute("data-restore-mode");
    const active = m === selectedRestoreMode;
    b.classList.toggle("is-active", active);
    b.setAttribute("aria-checked", active ? "true" : "false");
    if (m === "full") {
      b.disabled = !pendingRestoreCanFull;
    }
  });
  const fileName = pendingRestoreFile ? pendingRestoreFile.name : "backup.tar.gz";
  if (selectedRestoreMode === "full") {
    if (hint) hint.textContent = "Full SQLite DB replacement cannot run while the server is serving live WAL connections. Stop the server and run the command below.";
    if (opts) opts.classList.add("hidden");
    if (cliBox) {
      cliBox.textContent = "ngodingmcp import --mode full " + fileName;
      cliBox.classList.remove("hidden");
    }
    if (submitBtn) submitBtn.disabled = true;
  } else {
    if (hint) hint.textContent = "Preserves local workspaces and audit logs. Applied immediately via SQLite transaction.";
    if (opts) opts.classList.remove("hidden");
    if (cliBox) cliBox.classList.add("hidden");
    if (submitBtn) submitBtn.disabled = false;
  }
}

if (backupRestoreModal) {
  document.querySelectorAll("#backupRestoreModeToggle [data-restore-mode]").forEach((btn) => {
    btn.addEventListener("click", () => {
      const m = btn.getAttribute("data-restore-mode") || "portable";
      if (m === "full" && !pendingRestoreCanFull) return;
      selectedRestoreMode = m;
      syncRestoreModeUI();
    });
  });
  const closeRestoreModal = () => {
    pendingRestoreFile = null;
    if (backupRestoreModal.open) backupRestoreModal.close();
  };
  const closeBtn = $("backupRestoreClose");
  const cancelBtn = $("btnBackupRestoreCancel");
  if (closeBtn) closeBtn.addEventListener("click", closeRestoreModal);
  if (cancelBtn) cancelBtn.addEventListener("click", closeRestoreModal);

  const submitBtn = $("btnBackupRestoreSubmit");
  if (submitBtn) {
    submitBtn.addEventListener("click", async () => {
      if (!pendingRestoreFile || selectedRestoreMode !== "portable") return;
      const errEl = $("backupRestoreError");
      const statusEl = $("configBundleStatus");
      if (errEl) {
        errEl.textContent = "";
        errEl.classList.add("hidden");
      }
      const includeEnv = $("restoreIncludeEnv") ? $("restoreIncludeEnv").checked : true;
      const keepAuth = $("restoreKeepAuth") ? $("restoreKeepAuth").checked : true;
      const keepNet = $("restoreKeepNetwork") ? $("restoreKeepNetwork").checked : true;
      const newIdentity = $("restoreNewIdentity") ? $("restoreNewIdentity").checked : false;
      const qs = new URLSearchParams({
        mode: "portable",
        include_env: includeEnv ? "1" : "0",
        keep_local_auth: keepAuth ? "1" : "0",
        keep_local_network: keepNet ? "1" : "0",
        new_identity: newIdentity ? "1" : "0",
      });
      submitBtn.disabled = true;
      submitBtn.textContent = "Restoring…";
      try {
        const res = await fetch("/api/config/import?" + qs.toString(), {
          method: "POST",
          credentials: "same-origin",
          headers: { "Content-Type": "application/gzip" },
          body: pendingRestoreFile,
        });
        const data = await res.json().catch(() => ({}));
        if (res.status === 401) {
          location.href = "/login";
          return;
        }
        if (!res.ok) {
          throw new Error((data && data.error) || res.statusText || ("HTTP " + res.status));
        }
        const importedCount = Array.isArray(data.imported) ? data.imported.length : 0;
        const msg = "Restored " + importedCount + " item(s) from " + pendingRestoreFile.name + ". Restart server to apply env/settings changes.";
        if (statusEl) {
          statusEl.textContent = msg;
          statusEl.classList.remove("hidden");
        }
        closeRestoreModal();
        await uiAlert(msg, { title: "Restore complete" });
      } catch (err) {
        if (errEl) {
          errEl.textContent = "Restore failed: " + err.message;
          errEl.classList.remove("hidden");
        }
      } finally {
        submitBtn.disabled = selectedRestoreMode !== "portable";
        submitBtn.textContent = "Restore now";
      }
    });
  }
}

if (btnImportBundle && backupInspectInput) {
  btnImportBundle.addEventListener("click", () => {
    backupInspectInput.value = "";
    backupInspectInput.click();
  });
  backupInspectInput.addEventListener("change", async () => {
    const file = backupInspectInput.files && backupInspectInput.files[0];
    if (!file) return;
    const statusEl = $("configBundleStatus");
    const setBundleStatus = (msg) => {
      if (!statusEl) return;
      statusEl.textContent = msg;
      statusEl.classList.remove("hidden");
    };
    btnImportBundle.disabled = true;
    setBundleStatus("Inspecting " + file.name + "…");
    try {
      const res = await fetch("/api/config/inspect", {
        method: "POST",
        credentials: "same-origin",
        headers: { "Content-Type": "application/gzip" },
        body: file,
      });
      const data = await res.json().catch(() => ({}));
      if (res.status === 401) {
        location.href = "/login";
        return;
      }
      if (!res.ok) {
        throw new Error((data && data.error) || res.statusText || ("HTTP " + res.status));
      }
      const schema = data.manifest ? data.manifest.schema : "?";
      const mode = data.mode || "portable";
      const canFull = Boolean(data.canFull);
      const skillsCount = Array.isArray(data.skills) ? data.skills.length : 0;
      const summaryLines = [
        "Archive: " + file.name + " (schema " + schema + ", mode " + mode + ")",
        schema === 2
          ? "Workspaces: " + (data.workspaces || 0) + " · API keys: " + (data.apiKeys || 0) + " · OAuth tokens: " + (data.oauthTokens || 0) + " · Audit: " + (data.auditEvents || 0)
          : "Legacy JSON bundle",
        "Skills: " + skillsCount + " · Env: " + (data.hasEnv ? "Yes" : "No"),
      ];
      setBundleStatus("Verified " + file.name + " (schema " + schema + ", mode " + mode + ")");
      if (backupRestoreModal) {
        pendingRestoreFile = file;
        pendingRestoreCanFull = canFull;
        selectedRestoreMode = "portable";
        const sumEl = $("backupRestoreSummary");
        if (sumEl) sumEl.textContent = summaryLines.join("\n");
        const errEl = $("backupRestoreError");
        if (errEl) {
          errEl.textContent = "";
          errEl.classList.add("hidden");
        }
        syncRestoreModeUI();
        backupRestoreModal.showModal();
      } else {
        await uiAlert(summaryLines.join("\n"), { title: "Backup inspect" });
      }
    } catch (err) {
      setBundleStatus("Inspect failed: " + err.message);
      await uiAlert("Inspect failed: " + err.message, { title: "Backup inspect" });
    } finally {
      btnImportBundle.disabled = false;
    }
  });
}

function setDBStatus(msg) {
  const el = $("dbStoreStatus");
  if (!el) return;
  el.textContent = msg;
  el.classList.remove("hidden");
}

async function downloadFromAPI(url, fallbackName, btn, label) {
  if (btn) btn.disabled = true;
  setDBStatus("Downloading " + label + "…");
  try {
    const res = await fetch(url, { credentials: "same-origin" });
    if (res.status === 401) {
      location.href = "/login";
      return;
    }
    if (!res.ok) {
      let detail = res.statusText || ("HTTP " + res.status);
      try {
        const data = await res.json();
        if (data && data.error) detail = data.error;
      } catch {}
      throw new Error(detail);
    }
    const disp = res.headers.get("Content-Disposition") || "";
    const match = disp.match(/filename="([^"]+)"/);
    const filename = match ? match[1] : fallbackName;
    const blob = await res.blob();
    const objUrl = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = objUrl;
    a.download = filename;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(objUrl), 1000);
    setDBStatus("Downloaded " + filename);
  } catch (err) {
    setDBStatus(label + " failed: " + err.message);
  } finally {
    if (btn) btn.disabled = false;
  }
}

const btnExportDBAuditCSV = $("btnExportDBAuditCSV");
if (btnExportDBAuditCSV) {
  btnExportDBAuditCSV.addEventListener("click", () => {
    downloadFromAPI("/api/db/audit?format=csv&limit=500", "audit-events.csv", btnExportDBAuditCSV, "audit CSV");
  });
}

const btnLoadDBAudit = $("btnLoadDBAudit");
if (btnLoadDBAudit) {
  btnLoadDBAudit.addEventListener("click", async () => {
    const preview = $("dbAuditPreview");
    btnLoadDBAudit.disabled = true;
    setDBStatus("Loading recent audit events…");
    try {
      const res = await fetch("/api/db/audit?limit=25", { credentials: "same-origin" });
      if (res.status === 401) {
        location.href = "/login";
        return;
      }
      const data = await res.json();
      if (!res.ok) throw new Error((data && data.error) || ("HTTP " + res.status));
      const events = Array.isArray(data.events) ? data.events : [];
      if (preview) {
        if (events.length === 0) {
          preview.textContent = "No audit events found.";
        } else {
          preview.textContent = events.map((e) => {
            const ts = e.TS || e.ts || "";
            const ws = e.Workspace || e.workspace || "-";
            const tool = e.Tool || e.tool || "-";
            const resStr = e.Result || e.result || "ok";
            const path = e.Path || e.path || "";
            return `${ts} [${resStr}] ${ws} ${tool}${path ? " " + path : ""}`;
          }).join("\n");
        }
        preview.classList.remove("hidden");
      }
      setDBStatus(`Loaded ${events.length} audit event(s).`);
    } catch (err) {
      setDBStatus("Load audit failed: " + err.message);
    } finally {
      btnLoadDBAudit.disabled = false;
    }
  });
}

$("btnSave").addEventListener("click", saveFile);
$("btnNewFile").addEventListener("click", newFile);
$("btnNewFolder").addEventListener("click", newFolder);
$("btnRename").addEventListener("click", renameCurrent);
$("btnDelete").addEventListener("click", deleteCurrent);

// Any modal closes when its backdrop (the <dialog> element itself) is clicked,
// mirroring Escape. The process-logs modal has extra cleanup, wired to its
// "close" event in processes.js.
document.querySelectorAll("dialog.modal").forEach((dialog) => {
  dialog.addEventListener("click", (ev) => {
    if (ev.target !== dialog) return;
    if (dialog.id === "settingsModal") {
      requestCloseSettings();
    } else {
      dialog.close();
    }
  });
});

window.addEventListener("beforeunload", (ev) => {
  if (eventSource) eventSource.close();
  closeLogsStream();
  const tabs = ctx.getOpenTabs ? ctx.getOpenTabs() : [];
  if (state.dirty || tabs.some((t) => t && t.dirty)) {
    ev.preventDefault();
    ev.returnValue = "";
  }
});

function bindLogoutAnimation() {
  const form = $("logoutForm") || document.querySelector('form[action="/logout"]');
  if (!form) return;
  let submitting = false;
  const submitLogout = async () => {
    try {
      const res = await fetch(form.action || "/logout", {
        method: "POST",
        credentials: "same-origin",
      });
      if (res.ok || res.redirected || res.status === 401) {
        window.location.assign("/login");
        return;
      }
    } catch (_) {
      // Fall back to native form submit if fetch fails unexpectedly.
    }
    form.submit();
  };
  form.addEventListener("submit", (ev) => {
    ev.preventDefault();
    if (submitting) return;
    submitting = true;
    const btn = form.querySelector('button[type="submit"]');
    if (btn) btn.disabled = true;
    if (window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches) {
      submitLogout();
      return;
    }
    const overlay = document.createElement("div");
    overlay.className = "crt-logout-overlay";
    overlay.setAttribute("aria-hidden", "true");
    overlay.innerHTML = '<div class="crt-logout-flash"></div><div class="crt-logout-beam"></div><div class="crt-logout-dot"></div>';
    document.body.appendChild(overlay);
    document.body.classList.add("is-logging-out");
    window.setTimeout(submitLogout, 620);
  });
}

function registerServiceWorker() {
  if ("serviceWorker" in navigator) {
    window.addEventListener("load", () => {
      navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(() => {});
    });
  }
}

let settingsComponentSyncers = [];

function initComposableUI() {
  const syncers = [];
  const selectSpecs = [
    { id: "settingsRTKMode" },
    { id: "wsFormSensitive" },
    { id: "wsFormRunTier" },
    { id: "yoloDurationSelect" },
    { id: "shortcutsModeSelect", compact: true },
  ];
  for (const spec of selectSpecs) {
    const el = $(spec.id);
    if (!el) continue;
    const ctrl = enhanceSelect(el, { compact: !!spec.compact });
    if (ctrl) syncers.push(ctrl.sync);
  }

  const toggleSpecs = [
    { id: "settingsLoginFlashbang" },
    { id: "settingsRun" },
    { id: "settingsSensitive" },
    { id: "settingsLockScripts" },
    { id: "settingsDownload" },
    { id: "settingsRTKEnabled", compact: true },
    { id: "settingsRTKProcess" },
    { id: "settingsOAuth" },
    { id: "settingsAutoUpdateCheck" },
  ];
  for (const spec of toggleSpecs) {
    const el = $(spec.id);
    if (!el) continue;
    const ctrl = enhanceToggle(el, { compact: !!spec.compact });
    if (ctrl) syncers.push(ctrl.sync);
  }

  for (const id of ["procLogsFollow", "logsFollow", "uploadOverwrite"]) {
    const el = $(id);
    if (!el) continue;
    enhanceToggle(el, { compact: true });
  }

  const checkGrid = document.querySelector("#settingsModal .settings-check-grid");
  if (checkGrid) {
    const cardHead = checkGrid.closest(".settings-card")?.querySelector(".tier-card-head .tier-badge");
    const ctrl = enhanceChecklistGroup(checkGrid, {
      countTarget: cardHead || null,
      formatCount: (count) => `${count} hidden`,
    });
    if (ctrl) syncers.push(ctrl.sync);
  }

  settingsComponentSyncers = syncers;
}

function syncSettingsComponents() {
  for (const sync of settingsComponentSyncers) {
    sync();
  }
}

(async function init() {
  initComposableUI();
  updateUI();
  bindLogoutAnimation();
  connectWorkspaceEvents();
  registerServiceWorker();
  initYoloUI();
  initTunnelUI();
  initUpdateUI({
    openSettingsTab: async (tabName) => {
      if (typeof openSettingsModal === "function") {
        await openSettingsModal();
      }
      switchSettingsTab(tabName, true);
      refreshUpdateStatus();
    },
  });
  try {
    const info = await api("/info");
    $("rootPath").textContent = info.root;
    $("rootPath").title = info.root;
    showVersion(info);
    if (info.uploadMaxBytes > 0) upload.maxBytes = info.uploadMaxBytes;
    if (info.workspacesEnabled) {
      wsState.enabled = true;
      const wsTab = $("settingsTabWorkspaces");
      if (wsTab) {
        wsTab.dataset.wsHidden = "0";
        wsTab.classList.remove("hidden");
      }
      await loadWorkspaces().catch((err) => setStatus(err.message, true));
    } else {
      wsState.enabled = false;
      const wsTab = $("settingsTabWorkspaces");
      if (wsTab) {
        wsTab.dataset.wsHidden = "1";
        wsTab.classList.add("hidden");
      }
      wsState.data = wsState.data || { activeName: info.root ? info.root.split("/").filter(Boolean).pop() : "workspace", activeRoot: info.root || "", workspaces: [] };
      renderWorkspaceButton();
    }
    if (info.processesEnabled) {
      $("procPanel").classList.remove("hidden");
      await loadProcesses();
      startProcessPolling();
      document.addEventListener("visibilitychange", () => {
        if (!document.hidden && procLogs.name) {
          pollProcLogs();
        }
      });
    }
  } catch (err) {
    setStatus(err.message, true);
  }
  await loadTree();
})();
