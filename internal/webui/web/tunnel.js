// tunnel.js — Cloudflare Quick Tunnel card in Settings → Network & OAuth.

import { $, api, copyToClipboard, setStatus, showToast } from "./core.js";

const INSTALL_HINT =
  "Install cloudflared (e.g. from https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-arm64.deb) and reopen Settings.";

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

function renderTunnelWarnings(warnings, available) {
  const box = $("tunnelWarnings");
  if (!box) return;
  box.textContent = "";
  const items = Array.isArray(warnings) ? [...warnings] : [];
  if (!available) {
    items.unshift(`cloudflared not found in PATH or ~/.local/bin. ${INSTALL_HINT}`);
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
  const meta = $("tunnelMeta");

  const st = tunnelStatus.state || "stopped";
  const available = !!tunnelStatus.available;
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
      meta.textContent = `Binary: ${tunnelStatus.binaryPath} · ephemeral URL (does not overwrite Public URL)`;
    } else {
      meta.textContent = "Ephemeral HTTPS URL via trycloudflare.com (does not overwrite Public URL)";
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

  renderTunnelWarnings(tunnelStatus.warnings, available);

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

async function copyField(inputId, label) {
  const el = $(inputId);
  const val = el ? el.value.trim() : "";
  if (!val) return;
  try {
    await copyToClipboard(val);
    showToast(`${label} copied`, "success");
  } catch (_) {
    if (el) {
      el.focus();
      el.select();
    }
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

export function initTunnelUI() {
  if (!$("tunnelCard")) return;
  $("btnTunnelStart")?.addEventListener("click", startTunnel);
  $("btnTunnelStop")?.addEventListener("click", stopTunnel);
  $("btnTunnelCopyUrl")?.addEventListener("click", () => copyField("tunnelUrlValue", "Tunnel URL"));
  $("btnTunnelCopyMcp")?.addEventListener("click", () => copyField("tunnelMcpUrlValue", "MCP URL"));
}
