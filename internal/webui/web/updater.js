// updater.js — Web UI integration for release checking, update badge, and
// atomic binary replacement with post-restart /api/info polling.

import { $, api, setStatus } from "./core.js";
import { uiConfirm, uiAlert } from "./dialog.js";

let latestStatus = null;
let updating = false;
let pollTimer = null;

function formatBytes(bytes) {
  if (!bytes || bytes <= 0) return "";
  return (bytes / (1024 * 1024)).toFixed(1) + " MB";
}

function renderUpdateUI(st) {
  if (!st) return;
  latestStatus = st;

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
  const showCompare = Boolean(st.updateAvailable || (st.isDevBuild && st.latestVersion));
  if (arrowEl) arrowEl.classList.toggle("hidden", !showCompare);
  if (targetEl) {
    targetEl.classList.toggle("hidden", !showCompare);
    targetEl.textContent = st.latestVersion || "";
  }
  if (metaEl) {
    const parts = [];
    if (st.assetName) parts.push(st.assetName);
    if (st.assetSize > 0) parts.push(formatBytes(st.assetSize));
    metaEl.textContent = parts.join(" · ");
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
        ? "Running the latest verified CalVer release."
        : "No release check completed yet.";
    }
  }

  if (callout) {
    const msg = st.lastError || st.reason || "";
    callout.textContent = msg;
    callout.classList.toggle("hidden", !msg);
    callout.classList.toggle("is-err", Boolean(st.lastError));
  }

  if (notesBox && notesBody && notesTitle) {
    const showNotes = Boolean(st.updateAvailable && st.releaseNotes);
    notesBox.classList.toggle("hidden", !showNotes);
    if (showNotes) {
      notesTitle.textContent = "Release notes · " + (st.latestVersion || "");
      notesBody.textContent = st.releaseNotes;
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
    } else if (st.isDevBuild) {
      applyBtn.textContent = "Disabled (dev build)";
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
  const btn = $("btnCheckUpdates");
  if (btn) {
    btn.disabled = true;
    btn.textContent = "Checking…";
  }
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
    if (btn) {
      btn.disabled = false;
      btn.textContent = "Check now";
    }
  }
}

function pollUntilVersion(targetVersion) {
  if (pollTimer) {
    window.clearInterval(pollTimer);
    pollTimer = null;
  }
  let attempts = 0;
  const maxAttempts = 20;
  pollTimer = window.setInterval(async () => {
    attempts++;
    try {
      const info = await api("/info");
      if (info && info.version && info.version.startsWith(targetVersion)) {
        window.clearInterval(pollTimer);
        pollTimer = null;
        setStatus("updated to " + info.version, false);
        const verEl = $("appVersion");
        if (verEl) {
          verEl.textContent = info.version;
          verEl.classList.remove("has-update");
        }
        await refreshUpdateStatus();
        return;
      }
    } catch (_) {
      // Expected while systemd restarts the process.
    }
    if (attempts >= maxAttempts) {
      window.clearInterval(pollTimer);
      pollTimer = null;
      setStatus("server restart taking longer than expected — refresh page", true);
    }
  }, 1500);
}

async function applyUpdate() {
  if (!latestStatus || !latestStatus.canApply || updating) return;
  const target = latestStatus.latestVersion || "latest release";
  const willRestart = Boolean(latestStatus.canRestart);
  const ok = await uiConfirm(
    willRestart
      ? `Download, verify, replace the binary with ${target}, and restart ngodingmcp.service? Active connections will drop briefly.`
      : `Download, verify, and replace the binary with ${target}? You will need to restart NgodingMCP manually afterwards.`,
    {
      title: "Update NgodingMCP",
      okLabel: willRestart ? "Update & Restart" : "Replace binary",
    },
  );
  if (!ok) return;

  updating = true;
  renderUpdateUI(latestStatus);
  setStatus("updating to " + target + "…", false);
  try {
    const res = await api("/update/apply", { method: "POST" });
    if (res && res.restarted) {
      setStatus("restarting into " + target + "…", false);
      const modal = $("settingsModal");
      if (modal && modal.open) modal.close();
      pollUntilVersion(target);
    } else {
      await uiAlert((res && res.message) || "Binary replaced. Restart NgodingMCP manually.", {
        title: "Update complete",
      });
      setStatus("binary updated — manual restart required", false);
    }
  } catch (err) {
    setStatus("update failed: " + err.message, true);
    await uiAlert("Update failed: " + err.message, { title: "Update failed" });
  } finally {
    updating = false;
    await refreshUpdateStatus();
  }
}

export function initUpdateUI({ openSettingsTab }) {
  const pill = $("btnUpdatePill");
  const verEl = $("appVersion");
  const checkBtn = $("btnCheckUpdates");
  const applyBtn = $("btnApplyUpdate");
  const autoToggle = $("settingsAutoUpdateCheck");

  if (pill) pill.addEventListener("click", () => openSettingsTab("updates"));
  if (verEl) {
    verEl.style.cursor = "pointer";
    verEl.addEventListener("click", () => openSettingsTab("updates"));
  }
  if (checkBtn) checkBtn.addEventListener("click", checkForUpdates);
  if (applyBtn) applyBtn.addEventListener("click", applyUpdate);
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
}
