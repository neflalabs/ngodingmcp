// tunnel.js — Cloudflare Quick Tunnel card in Settings → Network & OAuth.

import { $, api, copyToClipboard, setStatus, showToast } from "./core.js";

const INSTALL_HINT =
  "Install cloudflared manually from https://github.com/cloudflare/cloudflared/releases and reopen Settings.";

let tunnelStatus = null;
let tunnelBusy = false;

function stateLabel(state) {
  switch (state) {
    case "running":
      return "Running";
    case "starting":
      return "Starting…";
    case "error":
      return "Error";
    default:
      return "Stopped";
  }
}

function renderTunnelWarnings(warnings, available, managedSupported) {
  const box = $("tunnelWarnings");
  if (!box) return;
  box.textContent = "";
  const items = Array.isArray(warnings) ? [...warnings] : [];
  if (tunnelStatus.latestCheck && tunnelStatus.latestCheck.warning) {
    items.unshift(tunnelStatus.latestCheck.warning);
  } else if (tunnelStatus.latestCheck && tunnelStatus.latestCheck.version && tunnelStatus.latestCheck.source === "github") {
    items.unshift(`Latest release checked from GitHub: v${tunnelStatus.latestCheck.version}`);
  }
  if (!available) {
    if (managedSupported) {
      items.unshift("cloudflared is not installed yet. Click \"Install cloudflared\" to download the official standalone binary (SHA256 verified).");
    } else {
      items.unshift(`cloudflared not found in PATH or ~/.local/bin. ${INSTALL_HINT}`);
    }
  }
  if (items.length === 0) {
    box.classList.add("hidden");
    return;
  }
  for (const text of items) {
    const line = document.createElement("div");
    line.className = "tunnel-warning-item";
    line.textContent = text;
    box.appendChild(line);
  }
  box.classList.remove("hidden");
}

function renderTunnelStatus(data) {
  tunnelStatus = data || { available: false, state: "stopped", warnings: [] };
  const badge = $("tunnelStateBadge");
  const urlsBox = $("tunnelUrls");
  const urlVal = $("tunnelUrlValue");
  const mcpVal = $("tunnelMcpUrlValue");
  const errBox = $("tunnelError");
  const btnStart = $("btnTunnelStart");
  const btnStop = $("btnTunnelStop");
  const btnDownload = $("btnTunnelDownload");
  const btnDelete = $("btnTunnelDelete");
  const btnCheck = $("btnTunnelCheck");
  const meta = $("tunnelMeta");

  const st = tunnelStatus.state || "stopped";
  const available = !!tunnelStatus.available;
  const managedSupported = !!tunnelStatus.managedSupported;
  const isManaged = tunnelStatus.source === "managed";
  const active = st === "running" || st === "starting";

  if (badge) {
    badge.textContent = stateLabel(st);
    badge.className = "tunnel-badge";
    if (st === "running") badge.classList.add("is-running");
    else if (st === "starting") badge.classList.add("is-starting");
    else if (st === "error") badge.classList.add("is-error");
  }

  if (meta) {
    if (tunnelStatus.binaryPath) {
      const srcLabel = isManaged
        ? `Managed v${tunnelStatus.managedVersion || "pinned"}`
        : "System";
      meta.textContent = `${srcLabel}: ${tunnelStatus.binaryPath} · ephemeral URL (Public URL does not need to be filled)`;
    } else {
      meta.textContent = "Ephemeral HTTPS URL via trycloudflare.com (Public URL does not need to be filled)";
    }
  }

  const hasUrl = !!tunnelStatus.url;
  if (urlsBox) urlsBox.classList.toggle("hidden", !hasUrl);
  if (urlVal) urlVal.value = tunnelStatus.url || "";
  if (mcpVal) mcpVal.value = tunnelStatus.mcpUrl || (tunnelStatus.url ? `${tunnelStatus.url}/mcp` : "");

  if (errBox) {
    if (tunnelStatus.error) {
      errBox.textContent = tunnelStatus.error;
      errBox.classList.remove("hidden");
    } else {
      errBox.textContent = "";
      errBox.classList.add("hidden");
    }
  }

  renderTunnelWarnings(tunnelStatus.warnings, available, managedSupported);

  if (btnCheck) {
    btnCheck.classList.toggle("hidden", !managedSupported || (available && !isManaged));
    btnCheck.disabled = tunnelBusy || active;
  }
  if (btnDownload) {
    btnDownload.classList.toggle("hidden", available || !managedSupported);
    btnDownload.disabled = tunnelBusy || active;
    if (!tunnelBusy && tunnelStatus.latestCheck && tunnelStatus.latestCheck.version) {
      btnDownload.textContent = `Install v${tunnelStatus.latestCheck.version}`;
    } else if (!tunnelBusy) {
      btnDownload.textContent = "Install cloudflared";
    }
  }
  if (btnDelete) {
    btnDelete.classList.toggle("hidden", !isManaged || active);
    btnDelete.disabled = tunnelBusy || active;
  }
  if (btnStart) {
    btnStart.disabled = tunnelBusy || !available || active;
  }
  if (btnStop) {
    btnStop.disabled = tunnelBusy || !active;
  }
}

export async function refreshTunnelStatus() {
  if (!$("tunnelCard")) return;
  try {
    const data = await api("/tunnel");
    renderTunnelStatus(data);
  } catch (err) {
    if ($("tunnelError")) {
      $("tunnelError").textContent = err.message || "Failed to load tunnel status";
      $("tunnelError").classList.remove("hidden");
    }
  }
}

async function copyField(inputId, btnId, label) {
  const el = $(inputId);
  const btn = $(btnId);
  const val = el ? el.value.trim() : "";
  if (!val) return;
  try {
    await copyToClipboard(val, el);
    if (btn) {
      if (!btn.dataset.origLabel) btn.dataset.origLabel = btn.textContent || "Copy";
      btn.textContent = "Copied";
      clearTimeout(btn._copyTimer);
      btn._copyTimer = setTimeout(() => {
        btn.textContent = btn.dataset.origLabel || "Copy";
      }, 1500);
    }
    showToast(`${label} copied`, "success");
  } catch (_) {
    if (el) {
      el.focus();
      el.select();
      if (typeof el.setSelectionRange === "function") {
        el.setSelectionRange(0, el.value.length);
      }
    }
    showToast(`Could not copy ${label} — selected for manual copy`, "error");
    setStatus(`Select and copy ${label}`, true);
  }
}

async function startTunnel() {
  if (tunnelBusy) return;
  tunnelBusy = true;
  if (tunnelStatus) renderTunnelStatus({ ...tunnelStatus, state: "starting", error: "" });
  try {
    const data = await api("/tunnel/start", { method: "POST" });
    renderTunnelStatus(data);
    if (data && data.url) {
      showToast("Quick Tunnel started", "success");
    }
  } catch (err) {
    setStatus("tunnel: " + err.message, true);
    if ($("tunnelError")) {
      $("tunnelError").textContent = err.message;
      $("tunnelError").classList.remove("hidden");
    }
    await refreshTunnelStatus();
  } finally {
    tunnelBusy = false;
    if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  }
}

async function stopTunnel() {
  if (tunnelBusy) return;
  tunnelBusy = true;
  if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  try {
    const data = await api("/tunnel/stop", { method: "POST" });
    renderTunnelStatus(data);
    showToast("Quick Tunnel stopped", "success");
  } catch (err) {
    setStatus("tunnel: " + err.message, true);
    await refreshTunnelStatus();
  } finally {
    tunnelBusy = false;
    if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  }
}

async function checkLatestBinary() {
  if (tunnelBusy) return;
  tunnelBusy = true;
  const btn = $("btnTunnelCheck");
  if (btn) {
    btn.textContent = "Checking…";
    btn.disabled = true;
  }
  if ($("tunnelError")) $("tunnelError").classList.add("hidden");
  try {
    const data = await api("/tunnel/binary/check", { method: "POST" });
    renderTunnelStatus(data);
    if (data && data.latestCheck && data.latestCheck.version) {
      const label = data.latestCheck.source === "github"
        ? `Latest cloudflared: v${data.latestCheck.version}`
        : `Fallback pinned cloudflared: v${data.latestCheck.version}`;
      showToast(label, "success");
    }
  } catch (err) {
    setStatus("tunnel: " + err.message, true);
    if ($("tunnelError")) {
      $("tunnelError").textContent = err.message;
      $("tunnelError").classList.remove("hidden");
    }
    await refreshTunnelStatus();
  } finally {
    tunnelBusy = false;
    if (btn) btn.textContent = "Check latest";
    if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  }
}

async function downloadBinary() {
  if (tunnelBusy) return;
  tunnelBusy = true;
  const btn = $("btnTunnelDownload");
  if (btn) {
    btn.textContent = "Downloading…";
    btn.disabled = true;
  }
  if ($("tunnelError")) $("tunnelError").classList.add("hidden");
  try {
    const data = await api("/tunnel/binary/download", { method: "POST" });
    renderTunnelStatus(data);
    showToast("cloudflared installed", "success");
  } catch (err) {
    setStatus("tunnel: " + err.message, true);
    if ($("tunnelError")) {
      $("tunnelError").textContent = err.message;
      $("tunnelError").classList.remove("hidden");
    }
    await refreshTunnelStatus();
  } finally {
    tunnelBusy = false;
    if (btn) btn.textContent = "Install cloudflared";
    if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  }
}

async function deleteBinary() {
  if (tunnelBusy) return;
  if (!window.confirm("Remove the managed cloudflared binary?")) return;
  tunnelBusy = true;
  if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  try {
    const data = await api("/tunnel/binary", { method: "DELETE" });
    renderTunnelStatus(data);
    showToast("Managed cloudflared removed", "success");
  } catch (err) {
    setStatus("tunnel: " + err.message, true);
    if ($("tunnelError")) {
      $("tunnelError").textContent = err.message;
      $("tunnelError").classList.remove("hidden");
    }
    await refreshTunnelStatus();
  } finally {
    tunnelBusy = false;
    if (tunnelStatus) renderTunnelStatus(tunnelStatus);
  }
}

export function initTunnelUI() {
  if (!$("tunnelCard")) return;
  $("btnTunnelCheck")?.addEventListener("click", checkLatestBinary);
  $("btnTunnelDownload")?.addEventListener("click", downloadBinary);
  $("btnTunnelDelete")?.addEventListener("click", deleteBinary);
  $("btnTunnelStart")?.addEventListener("click", startTunnel);
  $("btnTunnelStop")?.addEventListener("click", stopTunnel);
  $("btnTunnelCopyUrl")?.addEventListener("click", () => copyField("tunnelUrlValue", "btnTunnelCopyUrl", "Tunnel URL"));
  $("btnTunnelCopyMcp")?.addEventListener("click", () => copyField("tunnelMcpUrlValue", "btnTunnelCopyMcp", "MCP URL"));
}
