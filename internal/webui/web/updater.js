// updater.js — Web UI integration for release checking, update badge, and
// atomic binary replacement with post-restart /api/info polling.

import { $, api, setStatus } from "./core.js";
import { uiConfirm, uiAlert } from "./dialog.js";

let latestStatus = null;
let updating = false;
let pollTimer = null;
let progressPollTimer = null;
let checkCooldownUntil = 0;
let checkCooldownTimer = null;
let lastRenderedNotesKey = "";

const CHECK_COOLDOWN_MS = 30000;

function safeReleaseURL(raw) {
  if (!raw || typeof raw !== "string") return "";
  try {
    const u = new URL(raw.trim());
    if (u.protocol === "http:" || u.protocol === "https:") {
      return u.href;
    }
  } catch (_) {
    // Reject relative or malformed URLs.
  }
  return "";
}

function appendInlineMarkdown(parent, text) {
  const tokenRe = /(\[([^\]]+)\]\(([^)\s]+)\)|\*\*([^*]+)\*\*|`([^`]+)`|_([^_]+)_)/g;
  let last = 0;
  let match;
  while ((match = tokenRe.exec(text)) !== null) {
    if (match.index > last) {
      parent.appendChild(document.createTextNode(text.slice(last, match.index)));
    }
    if (match[2] !== undefined && match[3] !== undefined) {
      const safeHref = safeReleaseURL(match[3]);
      if (safeHref) {
        const a = document.createElement("a");
        a.href = safeHref;
        a.target = "_blank";
        a.rel = "noopener noreferrer";
        a.textContent = match[2];
        parent.appendChild(a);
      } else {
        parent.appendChild(document.createTextNode(match[2]));
      }
    } else if (match[4] !== undefined) {
      const strong = document.createElement("strong");
      strong.textContent = match[4];
      parent.appendChild(strong);
    } else if (match[5] !== undefined) {
      const code = document.createElement("code");
      code.textContent = match[5];
      parent.appendChild(code);
    } else if (match[6] !== undefined) {
      const em = document.createElement("em");
      em.textContent = match[6];
      parent.appendChild(em);
    }
    last = tokenRe.lastIndex;
  }
  if (last < text.length) {
    parent.appendChild(document.createTextNode(text.slice(last)));
  }
}

function renderReleaseNotesDOM(container, text) {
  container.textContent = "";
  const lines = String(text || "").split(/\r?\n/);
  let currentList = null;
  const flushList = () => {
    if (currentList) {
      container.appendChild(currentList);
      currentList = null;
    }
  };
  for (const rawLine of lines) {
    const line = rawLine.trim();
    if (!line) {
      flushList();
      continue;
    }
    const headingMatch = line.match(/^#{2,4}\s+(.+)$/);
    if (headingMatch) {
      flushList();
      const h = document.createElement("h4");
      appendInlineMarkdown(h, headingMatch[1]);
      container.appendChild(h);
      continue;
    }
    const bulletMatch = line.match(/^[-*]\s+(.+)$/);
    if (bulletMatch) {
      if (!currentList) {
        currentList = document.createElement("ul");
      }
      const li = document.createElement("li");
      appendInlineMarkdown(li, bulletMatch[1]);
      currentList.appendChild(li);
      continue;
    }
    flushList();
    const p = document.createElement("p");
    appendInlineMarkdown(p, line);
    container.appendChild(p);
  }
  flushList();
}

function updateCheckButtonCooldown() {
  const btn = $("btnCheckUpdates");
  if (!btn) return;
  const remaining = Math.ceil((checkCooldownUntil - Date.now()) / 1000);
  const formatLeft = (sec) => (sec >= 60 ? `${Math.ceil(sec / 60)}m` : `${sec}s`);
  if (remaining > 0) {
    btn.disabled = true;
    btn.textContent = `Check (${formatLeft(remaining)})`;
    if (!checkCooldownTimer) {
      checkCooldownTimer = window.setInterval(() => {
        const left = Math.ceil((checkCooldownUntil - Date.now()) / 1000);
        const b = $("btnCheckUpdates");
        if (left <= 0 || !b) {
          window.clearInterval(checkCooldownTimer);
          checkCooldownTimer = null;
          if (b && !updating) {
            b.disabled = false;
            b.textContent = "Check now";
          }
          return;
        }
        b.disabled = true;
        b.textContent = `Check (${formatLeft(left)})`;
      }, 1000);
    }
    return;
  }
  if (!updating) {
    btn.disabled = false;
    btn.textContent = "Check now";
  }
}

const UPDATE_PHASES = ["checking", "downloading", "verifying", "installing", "restarting"];

function setUpdateStepper(phase) {
  const stepper = $("updateStepper");
  if (!stepper) return;
  const activeIdx = phase === "done" ? UPDATE_PHASES.length : UPDATE_PHASES.indexOf(phase);
  stepper.querySelectorAll(".update-step").forEach((el) => {
    const idx = UPDATE_PHASES.indexOf(el.dataset.step);
    el.classList.remove("is-active", "is-done", "is-err");
    if (phase === "error") {
      if (idx === 0 && activeIdx < 0) el.classList.add("is-err");
      return;
    }
    if (activeIdx >= 0 && idx < activeIdx) {
      el.classList.add("is-done");
    } else if (idx === activeIdx) {
      el.classList.add("is-active");
    }
  });
}

function stopProgressPoll() {
  if (progressPollTimer) {
    if (progressPollTimer.stop) progressPollTimer.stop();
    if (progressPollTimer.timer) window.clearTimeout(progressPollTimer.timer);
    progressPollTimer = null;
  }
}

function renderProgressFromStatus(st) {
  const p = st && st.progress;
  if (!p || !p.phase) return;
  if (p.phase === "downloading") {
    const got = p.downloadedBytes || 0;
    const total = p.totalBytes || st.assetSize || 0;
    if (total > 0) {
      const pct = Math.min(99, Math.round((got / total) * 100));
      setUpdateProgress(
        true,
        p.message || "Downloading release…",
        `${formatBytes(got)} / ${formatBytes(total)} (${pct}%)`,
        Math.round(pct * 0.65),
        "downloading",
      );
      return;
    }
    setUpdateProgress(true, p.message || "Downloading release…", formatBytes(got), null, "downloading");
    return;
  }
  if (p.phase === "checking") {
    setUpdateProgress(true, p.message || "Checking GitHub Releases…", "", null, "checking");
  } else if (p.phase === "verifying") {
    setUpdateProgress(true, p.message || "Verifying SHA-256 & Ed25519…", "70%", 70, "verifying");
  } else if (p.phase === "installing") {
    setUpdateProgress(true, p.message || "Installing binary…", "82%", 82, "installing");
  } else if (p.phase === "restarting") {
    setUpdateProgress(true, p.message || "Restarting ngodingmcp.service…", "90%", 90, "restarting");
  } else if (p.phase === "done") {
    setUpdateProgress(true, p.message || "Update complete", "100%", 100, "done");
  }
}

function startProgressPoll() {
  stopProgressPoll();
  let stopped = false;
  progressPollTimer = { stop: () => { stopped = true; } };
  const tick = async () => {
    if (stopped) return;
    try {
      const st = await api("/update/status");
      if (st && st.progress && st.progress.phase) {
        renderProgressFromStatus(st);
      }
    } catch (_) {
      // Expected while server begins restarting.
    }
    if (!stopped) progressPollTimer.timer = window.setTimeout(tick, 250);
  };
  progressPollTimer.timer = window.setTimeout(tick, 250);
}

function formatBytes(bytes) {
  if (!bytes || bytes <= 0) return "";
  return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}

function setUpdateProgress(visible, label = "", step = "", pct = null, phase = "") {
  const box = $("updateProgress");
  const labelEl = $("updateProgressLabel");
  const stepEl = $("updateProgressStep");
  const bar = $("updateProgressBar");
  if (!box) return;
  box.classList.toggle("hidden", !visible);
  if (!visible) {
    setUpdateStepper("");
    return;
  }
  if (phase) setUpdateStepper(phase);
  if (labelEl) labelEl.textContent = label;
  if (stepEl) stepEl.textContent = step;
  if (bar) {
    if (pct === null || pct === undefined) {
      bar.classList.add("is-indeterminate");
      bar.style.width = "";
    } else {
      bar.classList.remove("is-indeterminate");
      const clamped = Math.max(0, Math.min(100, pct));
      bar.style.width = clamped + "%";
    }
  }
}

function renderUpdateUI(st) {
  if (!st) return;
  latestStatus = st;
  if (st.retryAfter) {
    const retryAt = Date.parse(st.retryAfter);
    if (Number.isFinite(retryAt) && retryAt > checkCooldownUntil) {
      checkCooldownUntil = retryAt;
    }
  }
  updateCheckButtonCooldown();

  const pill = $("btnUpdatePill");
  const pillText = $("updatePillText");
  const tabDot = $("settingsUpdateDot");
  const verEl = $("appVersion");

  if (pill) {
    pill.classList.toggle("hidden", !st.updateAvailable);
    if (pillText && st.latestVersion) {
      pillText.textContent = st.latestVersion + " available";
    }
  }
  if (tabDot) tabDot.classList.toggle("hidden", !st.updateAvailable);
  if (verEl) verEl.classList.toggle("has-update", Boolean(st.updateAvailable));

  const hero = $("updateHero");
  const title = $("updateHeroTitle");
  const badge = $("updateHeroBadge");
  const sub = $("updateHeroSub");
  const curEl = $("updateVerCurrent");
  const arrowEl = $("updateVerArrow");
  const targetEl = $("updateVerTarget");
  const metaEl = $("updateVerMeta");
  const callout = $("updateHeroCallout");
  const notesBox = $("updateNotesBox");
  const notesBody = $("updateNotesBody");
  const notesTitle = $("updateNotesTitle");
  const applyBtn = $("btnApplyUpdate");
  const autoToggle = $("settingsAutoUpdateCheck");
  const exePathEl = $("updateMetaExe");
  const restartModeEl = $("updateMetaRestart");
  const checkedEl = $("updateMetaChecked");

  if (curEl) curEl.textContent = st.currentVersion || "unknown";
  const showCompare = Boolean(st.updateAvailable);
  if (arrowEl) arrowEl.classList.toggle("hidden", !showCompare);
  if (targetEl) {
    targetEl.classList.toggle("hidden", !showCompare);
    targetEl.textContent = st.latestVersion || "";
  }
  if (metaEl) {
    if (st.isDevBuild) {
      metaEl.textContent = st.latestVersion ? "Latest release: " + st.latestVersion : "";
    } else {
      const parts = [];
      if (st.assetName) parts.push(st.assetName);
      if (st.assetSize > 0) parts.push(formatBytes(st.assetSize));
      metaEl.textContent = parts.join(" · ");
    }
  }

  if (hero) {
    hero.classList.toggle("state-available", Boolean(st.updateAvailable));
    hero.classList.toggle("state-dev", Boolean(st.isDevBuild));
  }

  if (title && badge && sub) {
    if (st.isDevBuild) {
      title.textContent = "Local development build";
      badge.textContent = "Dev";
      badge.className = "tier-badge tier-badge-warn";
      sub.textContent = "Built from source or with uncommitted changes.";
    } else if (st.updateAvailable) {
      title.textContent = "Update available";
      badge.textContent = "CalVer";
      badge.className = "tier-badge update-badge-accent";
      sub.textContent = "Signed release from GitHub Releases (neflalabs/ngodingmcp).";
    } else {
      title.textContent = "Up to date";
      badge.textContent = "Latest";
      badge.className = "tier-badge update-badge-ok";
      sub.textContent = st.latestVersion
        ? "Up to date."
        : "Not checked yet.";
    }
  }

  if (callout) {
    const msg = st.lastError || st.reason || "";
    callout.textContent = msg;
    callout.classList.toggle("hidden", !msg);
    callout.classList.toggle("is-err", Boolean(st.lastError));
  }

  if (notesBox && notesBody && notesTitle) {
    const releaseHref = safeReleaseURL(st.releaseURL);
    const hasNotes = Boolean(st.releaseNotes && st.releaseNotes.trim());
    const showNotes = Boolean(st.updateAvailable && (hasNotes || releaseHref));
    notesBox.classList.toggle("hidden", !showNotes);
    const notesLink = $("updateNotesLink");
    if (notesLink) {
      if (releaseHref) {
        notesLink.href = releaseHref;
        notesLink.classList.remove("hidden");
      } else {
        notesLink.removeAttribute("href");
        notesLink.classList.add("hidden");
      }
    }
    if (showNotes) {
      notesTitle.textContent = "Release notes · " + (st.latestVersion || "");
      const bodyText = hasNotes ? st.releaseNotes : "Release notes are available on GitHub.";
      const notesKey = (st.latestVersion || "") + "\0" + bodyText;
      if (notesKey !== lastRenderedNotesKey) {
        lastRenderedNotesKey = notesKey;
        renderReleaseNotesDOM(notesBody, bodyText);
      }
    } else {
      lastRenderedNotesKey = "";
    }
  }

  if (exePathEl) exePathEl.textContent = st.executablePath || "unknown";
  if (restartModeEl) {
    restartModeEl.textContent = st.canRestart
      ? "systemctl --user --no-block restart ngodingmcp.service"
      : "manual restart required (not in systemd user service)";
  }
  if (checkedEl) {
    checkedEl.textContent = st.checkedAt
      ? new Date(st.checkedAt).toLocaleString()
      : "not checked yet";
  }
  if (autoToggle && typeof st.autoCheck === "boolean") {
    autoToggle.checked = st.autoCheck;
  }

  if (applyBtn) {
    applyBtn.disabled = updating || !st.canApply;
    if (updating) {
      applyBtn.textContent = "Updating…";
    } else if (!st.updateAvailable) {
      applyBtn.textContent = "Up to date";
    } else if (!st.canApply) {
      applyBtn.textContent = "Cannot apply update";
    } else if (st.canRestart) {
      applyBtn.textContent = "Update & Restart";
    } else {
      applyBtn.textContent = "Replace binary";
    }
  }
}

export async function refreshUpdateStatus() {
  try {
    const st = await api("/update/status");
    renderUpdateUI(st);
    return st;
  } catch (_) {
    // Non-admin or unconfigured updater: keep badge hidden silently.
    return null;
  }
}

async function checkForUpdates() {
  if (Date.now() < checkCooldownUntil) {
    updateCheckButtonCooldown();
    return;
  }
  const btn = $("btnCheckUpdates");
  if (btn) {
    btn.disabled = true;
    btn.setAttribute("aria-busy", "true");
    btn.textContent = "Checking…";
  }
  setUpdateProgress(true, "Checking GitHub Releases…", "Please wait", null, "checking");
  try {
    const st = await api("/update/check", { method: "POST" });
    renderUpdateUI(st);
    setStatus(
      st.updateAvailable
        ? "update available: " + st.latestVersion
        : "no newer release available",
      false,
    );
  } catch (err) {
    setStatus("update check failed: " + err.message, true);
    await refreshUpdateStatus();
  } finally {
    if (btn) btn.removeAttribute("aria-busy");
    if (!updating) setUpdateProgress(false);
    const minCooldown = Date.now() + CHECK_COOLDOWN_MS;
    if (checkCooldownUntil < minCooldown) checkCooldownUntil = minCooldown;
    updateCheckButtonCooldown();
  }
}

function pollUntilVersion(targetVersion, { actionLabel = "Updated" } = {}) {
  if (pollTimer) {
    window.clearInterval(pollTimer);
    pollTimer = null;
  }
  const want = (targetVersion && targetVersion !== "unknown") ? targetVersion : "";
  let attempts = 0;
  let sawRestart = false;
  const maxAttempts = 20;
  setUpdateProgress(true, "Restarting ngodingmcp.service…", `0/${maxAttempts}`, 90, "restarting");
  pollTimer = window.setInterval(async () => {
    attempts++;
    const pct = 90 + Math.round((attempts / maxAttempts) * 9);
    const label = want
      ? `Waiting for ${want} to come back online…`
      : "Waiting for server to come back online…";
    setUpdateProgress(true, label, `${attempts}/${maxAttempts}`, pct, "restarting");
    try {
      const info = await api("/info");
      const curVer = (info && info.version) ? String(info.version) : "";
      const matched = curVer && (want ? curVer.startsWith(want) : sawRestart);
      if (matched) {
        window.clearInterval(pollTimer);
        pollTimer = null;
        updating = false;
        setUpdateProgress(true, `${actionLabel} to ${curVer}`, "100%", 100, "done");
        setStatus(`${actionLabel.toLowerCase()} to ${curVer}`, false);
        const verEl = $("appVersion");
        if (verEl) {
          verEl.textContent = curVer;
          verEl.classList.remove("has-update");
        }
        await Promise.all([refreshUpdateStatus(), refreshUpdateBackups()]);
        window.setTimeout(() => {
          if (!updating) setUpdateProgress(false);
        }, 1800);
        return;
      }
    } catch (_) {
      sawRestart = true;
      // Expected while systemd restarts the process.
    }
    if (attempts >= maxAttempts) {
      window.clearInterval(pollTimer);
      pollTimer = null;
      updating = false;
      setUpdateProgress(false);
      await Promise.all([refreshUpdateStatus(), refreshUpdateBackups()]);
      setStatus("server restart taking longer than expected — refresh page", true);
    }
  }, 1500);
}

async function applyUpdate() {
  if (!latestStatus || !latestStatus.canApply || updating) return;
  const target = latestStatus.latestVersion || "latest release";
  const willRestart = Boolean(latestStatus.canRestart);
  const checkBtn = $("btnCheckUpdates");
  const ok = await uiConfirm(
    willRestart
      ? `Update to ${target} and restart? Connections will drop briefly.`
      : `Replace binary with ${target}? Manual restart required.`,
    {
      title: "Update NgodingMCP",
      okLabel: willRestart ? "Update & Restart" : "Replace binary",
    },
  );
  if (!ok) return;

  updating = true;
  if (checkBtn) checkBtn.disabled = true;
  renderUpdateUI(latestStatus);
  setUpdateProgress(true, `Downloading ${target}…`, "Starting", 0, "downloading");
  startProgressPoll();
  setStatus("updating to " + target + "…", false);
  let waitingRestart = false;
  try {
    const res = await api("/update/apply", { method: "POST" });
    stopProgressPoll();
    if (res && res.restarted) {
      waitingRestart = true;
      setStatus("restarting into " + target + "…", false);
      pollUntilVersion(target);
    } else {
      setUpdateProgress(true, `Binary replaced with ${target}`, "Manual restart", 100, "done");
      await uiAlert((res && res.message) || "Binary replaced. Restart NgodingMCP manually.", {
        title: "Update complete",
      });
      setStatus("binary updated — manual restart required", false);
    }
  } catch (err) {
    stopProgressPoll();
    setUpdateProgress(false);
    setStatus("update failed: " + err.message, true);
    await uiAlert("Update failed: " + err.message, { title: "Update failed" });
  } finally {
    if (!waitingRestart) {
      updating = false;
      if (checkBtn) checkBtn.disabled = false;
      await refreshUpdateStatus();
    } else if (checkBtn) {
      checkBtn.disabled = false;
    }
  }
}

export function initUpdateUI({ openSettingsTab }) {
  const pill = $("btnUpdatePill");
  const verEl = $("appVersion");
  const checkBtn = $("btnCheckUpdates");
  const applyBtn = $("btnApplyUpdate");
  const autoToggle = $("settingsAutoUpdateCheck");
  const refreshBackupsBtn = $("btnRefreshBackups");
  const pruneBackupsBtn = $("btnPruneBackups");

  if (pill) pill.addEventListener("click", () => openSettingsTab("updates"));
  if (verEl) {
    verEl.style.cursor = "pointer";
    verEl.addEventListener("click", () => openSettingsTab("updates"));
  }
  if (checkBtn) checkBtn.addEventListener("click", checkForUpdates);
  if (applyBtn) applyBtn.addEventListener("click", applyUpdate);
  if (refreshBackupsBtn) {
    refreshBackupsBtn.addEventListener("click", async () => {
      const prev = refreshBackupsBtn.textContent;
      refreshBackupsBtn.disabled = true;
      refreshBackupsBtn.textContent = "Refreshing…";
      try {
        await refreshUpdateBackups({ reportError: true });
      } finally {
        refreshBackupsBtn.disabled = false;
        refreshBackupsBtn.textContent = prev;
      }
    });
  }
  if (pruneBackupsBtn) pruneBackupsBtn.addEventListener("click", pruneBackups);
  if (autoToggle) {
    autoToggle.addEventListener("change", async () => {
      try {
        const st = await api("/update/config", {
          method: "PUT",
          body: { autoCheck: autoToggle.checked },
        });
        renderUpdateUI(st);
      } catch (err) {
        autoToggle.checked = !autoToggle.checked;
        setStatus("update setting failed: " + err.message, true);
      }
    });
  }

  refreshUpdateStatus();
  refreshUpdateBackups();
}

function renderUpdateBackups(data) {
  const listEl = $("updateBackupsList");
  const hintEl = $("updateBackupsHint");
  if (!listEl) return;
  const backups = (data && Array.isArray(data.backups)) ? data.backups : [];
  const keepLast = (data && typeof data.keepLast === "number") ? data.keepLast : 3;
  if (hintEl) {
    hintEl.textContent = `Keeps ${keepLast} newest. Restore backs up current first.`;
  }
  listEl.textContent = "";
  if (backups.length === 0) {
    const empty = document.createElement("div");
    empty.className = "upload-hint";
    empty.textContent = "No .nfla.prev snapshots found.";
    listEl.appendChild(empty);
    return;
  }
  for (const item of backups) {
    const row = document.createElement("div");
    row.className = "update-backup-row";

    const main = document.createElement("div");
    main.className = "update-backup-main";

    const title = document.createElement("div");
    title.className = "update-backup-title";
    const ver = document.createElement("span");
    ver.textContent = item.version || "unknown";
    title.appendChild(ver);
    if (item.isCurrentMatch) {
      const badge = document.createElement("span");
      badge.className = "tier-badge";
      badge.textContent = "Current";
      title.appendChild(badge);
    }

    const name = document.createElement("div");
    name.className = "update-backup-name";
    name.textContent = item.name;

    const meta = document.createElement("div");
    meta.className = "update-backup-meta";
    const ts = item.createdAt ? new Date(item.createdAt).toLocaleString() : "-";
    meta.textContent = `${formatBytes(item.sizeBytes || 0)} · ${ts}`;

    main.append(title, name, meta);

    const btns = document.createElement("div");
    btns.className = "update-backup-btns";

    const restoreBtn = document.createElement("button");
    restoreBtn.type = "button";
    restoreBtn.className = "ghost";
    restoreBtn.textContent = "Restore";
    restoreBtn.disabled = Boolean(item.isCurrentMatch) || updating;
    restoreBtn.addEventListener("click", () => restoreBackup(item));

    const delBtn = document.createElement("button");
    delBtn.type = "button";
    delBtn.className = "ghost danger";
    delBtn.textContent = "Delete";
    delBtn.disabled = updating;
    delBtn.addEventListener("click", () => deleteBackup(item));

    btns.append(restoreBtn, delBtn);
    row.append(main, btns);
    listEl.appendChild(row);
  }
}

export async function refreshUpdateBackups({ reportError = false } = {}) {
  const listEl = $("updateBackupsList");
  try {
    const data = await api("/update/backups");
    renderUpdateBackups(data);
  } catch (err) {
    const msg = (err && err.message) ? err.message : "request failed";
    if (listEl) {
      listEl.textContent = "";
      const note = document.createElement("div");
      note.className = "upload-hint";
      note.textContent = `Failed to load snapshots: ${msg}`;
      listEl.appendChild(note);
    }
    if (reportError) {
      setStatus("backups: " + msg, true);
    }
  }
}

async function restoreBackup(item) {
  if (!item || !item.name || updating) return;
  const ok = await uiConfirm(
    `Restore ${item.version || item.name}? Current binary will be backed up first.`,
    { title: "Restore backup snapshot", okLabel: "Restore" },
  );
  if (!ok) return;
  updating = true;
  let waitingRestart = false;
  try {
    setStatus("restoring " + (item.version || item.name) + "…", false);
    const res = await api("/update/rollback", { method: "POST", body: { name: item.name } });
    if (res && res.restarting) {
      waitingRestart = true;
      pollUntilVersion(res.restoredVersion || "", { actionLabel: "Restored" });
    } else {
      await uiAlert((res && res.message) || "Snapshot restored. Restart NgodingMCP manually.", {
        title: "Restore complete",
      });
    }
  } catch (err) {
    setStatus("restore failed: " + err.message, true);
    await uiAlert("Restore failed: " + err.message, { title: "Restore failed" });
  } finally {
    if (!waitingRestart) {
      updating = false;
      await refreshUpdateBackups();
    }
  }
}

async function deleteBackup(item) {
  if (!item || !item.name || updating) return;
  const ok = await uiConfirm(
    `Delete ${item.name} (${formatBytes(item.sizeBytes || 0)})?`,
    { title: "Delete backup", okLabel: "Delete", danger: true },
  );
  if (!ok) return;
  try {
    await api("/update/backups/" + encodeURIComponent(item.name), { method: "DELETE" });
    setStatus("deleted backup " + item.name, false);
    await refreshUpdateBackups();
  } catch (err) {
    setStatus("delete backup failed: " + err.message, true);
    await uiAlert("Delete backup failed: " + err.message, { title: "Delete failed" });
  }
}

async function pruneBackups() {
  if (updating) return;
  const ok = await uiConfirm(
    "Keep only the 3 newest snapshots?",
    { title: "Prune old backups", okLabel: "Prune", danger: true },
  );
  if (!ok) return;
  try {
    const res = await api("/update/backups/prune", { method: "POST", body: { keepLast: 3 } });
    const count = (res && Array.isArray(res.removed)) ? res.removed.length : 0;
    const freed = (res && res.freedBytes) ? formatBytes(res.freedBytes) : "0 B";
    setStatus(`pruned ${count} backup(s), freed ${freed}`, false);
    await refreshUpdateBackups();
  } catch (err) {
    setStatus("prune failed: " + err.message, true);
    await uiAlert("Prune failed: " + err.message, { title: "Prune failed" });
  }
}
