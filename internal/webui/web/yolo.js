// yolo.js — Temporary time-boxed YOLO mode UI (header countdown badge + re-auth modal).

import { $, api, setStatus } from "./core.js";

let yoloExpiresAtMs = 0;
let yoloTickTimer = null;
let yoloPollTimer = null;
let yoloAvailable = false;
let yoloPrevTier = "ops";

function formatMMSS(totalSec) {
  const s = Math.max(0, Math.floor(totalSec));
  const m = Math.floor(s / 60);
  const r = s % 60;
  return `${String(m).padStart(2, "0")}:${String(r).padStart(2, "0")}`;
}

function updateYoloDOM(active, remainingSec, prevTier) {
  const badge = $("yoloBadge");
  const countdown = $("yoloCountdown");
  const settingsBox = $("yoloSettingsBox");
  const settingsStatus = $("yoloSettingsStatus");
  const openBtn = $("btnOpenYoloModal");
  const disableSettingsBtn = $("btnDisableYoloSettings");

  if (settingsBox) {
    settingsBox.classList.toggle("hidden", !yoloAvailable);
  }
  if (badge) {
    badge.classList.toggle("hidden", !active);
  }
  if (countdown && active) {
    countdown.textContent = formatMMSS(remainingSec);
  }
  if (settingsStatus) {
    if (active) {
      settingsStatus.textContent = `Active — auto-reverts to ${prevTier || "ops"} in ${formatMMSS(remainingSec)}.`;
      settingsStatus.classList.add("is-active");
    } else {
      settingsStatus.textContent = `Inactive (running tier: ${prevTier || "ops"}).`;
      settingsStatus.classList.remove("is-active");
    }
  }
  if (openBtn) openBtn.classList.toggle("hidden", active);
  if (disableSettingsBtn) disableSettingsBtn.classList.toggle("hidden", !active);
}

function stopTicker() {
  if (yoloTickTimer) {
    clearInterval(yoloTickTimer);
    yoloTickTimer = null;
  }
}

function applyYoloStatus(data) {
  yoloAvailable = !!data?.available;
  const active = !!data?.active;
  const prevTier = data?.prevTier || "ops";
  yoloPrevTier = prevTier;

  if (active && data.expiresAt) {
    yoloExpiresAtMs = Date.parse(data.expiresAt);
    const rem = Math.max(0, Math.ceil((yoloExpiresAtMs - Date.now()) / 1000));
    updateYoloDOM(true, rem, prevTier);
    if (!yoloTickTimer) {
      yoloTickTimer = setInterval(() => {
        const left = Math.ceil((yoloExpiresAtMs - Date.now()) / 1000);
        if (left <= 0) {
          stopTicker();
          yoloExpiresAtMs = 0;
          refreshYoloStatus();
          return;
        }
        updateYoloDOM(true, left, yoloPrevTier);
      }, 1000);
    }
  } else {
    yoloExpiresAtMs = 0;
    stopTicker();
    updateYoloDOM(false, 0, prevTier);
  }
}

export async function refreshYoloStatus() {
  try {
    const data = await api("/yolo");
    applyYoloStatus(data);
  } catch {
    // Keep last known state on transient network failure.
  }
}

async function disableYolo() {
  try {
    const data = await api("/yolo/disable", { method: "POST" });
    applyYoloStatus(data);
    setStatus("YOLO mode disabled.");
  } catch (err) {
    setStatus(err.message || "Failed to disable YOLO mode", true);
  }
}

function openYoloModal() {
  const modal = $("yoloModal");
  const errEl = $("yoloModalError");
  const tokEl = $("yoloTokenInput");
  if (errEl) {
    errEl.textContent = "";
    errEl.classList.add("hidden");
  }
  if (tokEl) tokEl.value = "";
  if (modal && typeof modal.showModal === "function") {
    modal.showModal();
    if (tokEl) tokEl.focus();
  }
}

function closeYoloModal() {
  const modal = $("yoloModal");
  if (modal && modal.open) modal.close();
}

async function submitEnableYolo(e) {
  e.preventDefault();
  const durEl = $("yoloDurationSelect");
  const tokEl = $("yoloTokenInput");
  const errEl = $("yoloModalError");
  const submitBtn = $("btnYoloEnableSubmit");
  const durationMinutes = Number(durEl?.value || 5);
  const token = (tokEl?.value || "").trim();

  if (!token) {
    if (errEl) {
      errEl.textContent = "Auth token is required.";
      errEl.classList.remove("hidden");
    }
    return;
  }

  if (submitBtn) submitBtn.disabled = true;
  if (errEl) errEl.classList.add("hidden");
  try {
    const data = await api("/yolo/enable", {
      method: "POST",
      body: JSON.stringify({ durationMinutes, token }),
    });
    applyYoloStatus(data);
    closeYoloModal();
    setStatus(`YOLO mode enabled for ${durationMinutes}m.`);
  } catch (err) {
    if (errEl) {
      errEl.textContent = err.message || "Failed to enable YOLO mode.";
      errEl.classList.remove("hidden");
    }
  } finally {
    if (submitBtn) submitBtn.disabled = false;
  }
}

export function initYoloUI() {
  const openBtn = $("btnOpenYoloModal");
  const closeBtn = $("yoloModalClose");
  const cancelBtn = $("btnYoloCancel");
  const form = $("yoloForm");
  const disableHeaderBtn = $("btnYoloDisableHeader");
  const disableSettingsBtn = $("btnDisableYoloSettings");

  if (openBtn) openBtn.addEventListener("click", openYoloModal);
  if (closeBtn) closeBtn.addEventListener("click", closeYoloModal);
  if (cancelBtn) cancelBtn.addEventListener("click", closeYoloModal);
  if (form) form.addEventListener("submit", submitEnableYolo);
  if (disableHeaderBtn) disableHeaderBtn.addEventListener("click", disableYolo);
  if (disableSettingsBtn) disableSettingsBtn.addEventListener("click", disableYolo);

  refreshYoloStatus();
  if (!yoloPollTimer) {
    yoloPollTimer = setInterval(() => {
      if (!document.hidden) refreshYoloStatus();
    }, 15000);
  }
}
