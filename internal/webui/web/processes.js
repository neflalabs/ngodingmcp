// processes.js — Background processes sidebar panel and live log viewer modal.

import { $, api, setStatus, formatProcDuration } from "./core.js";
import { uiConfirm } from "./dialog.js";

// Cap the lines kept in the viewer so a chatty dev server cannot grow the page forever.
const PROC_LOG_MAX_LINES = 5000;
const PROC_POLL_ACTIVE_MS = 3000;
const PROC_POLL_IDLE_MS = 15000;
const PROC_LOG_POLL_ACTIVE_MS = 1000;
const PROC_LOG_POLL_ERROR_MS = 3000;

export const procLogs = { name: null, after: 0, pid: null, timer: null, busy: false, lines: 0 };

let procPollEnabled = false;
let procPollTimer = null;
let hasRunningProcs = false;

function scheduleProcessPoll() {
  if (!procPollEnabled) return;
  clearTimeout(procPollTimer);
  if (document.hidden) return;
  procPollTimer = setTimeout(() => {
    if (!document.hidden) {
      loadProcesses();
    } else {
      scheduleProcessPoll();
    }
  }, hasRunningProcs ? PROC_POLL_ACTIVE_MS : PROC_POLL_IDLE_MS);
}

let procVisibilityBound = false;

export function startProcessPolling() {
  procPollEnabled = true;
  if (!procVisibilityBound) {
    procVisibilityBound = true;
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden) scheduleProcessPoll();
    });
  }
  scheduleProcessPoll();
}

export function procStatus(p) {
  if (p.running && p.stopping) return "stopping";
  if (p.running && !p.ready) return "starting";
  if (p.running) return "running";
  return "exited";
}

function buildProcItem(p) {
  const li = document.createElement("li");
  li.className = "proc-item";
  li.dataset.procName = p.name;
  li.tabIndex = 0;
  li.addEventListener("click", () => openProcLogs(p.name));
  li.addEventListener("keydown", (ev) => {
    if (ev.target !== li) return;
    if (ev.key === "Enter" || ev.key === " ") {
      ev.preventDefault();
      openProcLogs(p.name);
    }
  });

  const dot = document.createElement("span");
  dot.className = "proc-dot";

  const meta = document.createElement("span");
  meta.className = "proc-meta";
  const name = document.createElement("div");
  name.className = "proc-name";
  name.textContent = p.name;
  const sub = document.createElement("div");
  sub.className = "proc-sub";
  meta.append(name, sub);

  const stop = document.createElement("button");
  stop.className = "proc-stop";
  stop.textContent = "stop";
  stop.addEventListener("click", async (ev) => {
    ev.stopPropagation();
    stop.disabled = true;
    try {
      await api("/processes/" + encodeURIComponent(p.name) + "/stop", {
        method: "POST",
        body: { wait: false },
      });
      setStatus("stopping " + p.name);
    } catch (err) {
      setStatus("stop " + p.name + ": " + err.message, true);
    }
    loadProcesses();
  });

  const restart = document.createElement("button");
  restart.className = "proc-restart";
  restart.textContent = "restart";
  restart.title = "Restart " + p.name;
  restart.addEventListener("click", (ev) => {
    ev.stopPropagation();
    restartProcess(p.name, restart);
  });

  const remove = document.createElement("button");
  remove.className = "proc-remove";
  remove.textContent = "remove";
  remove.title = "Remove exited " + p.name;
  remove.addEventListener("click", async (ev) => {
    ev.stopPropagation();
    remove.disabled = true;
    try {
      await api("/processes/" + encodeURIComponent(p.name), { method: "DELETE" });
      if (procLogs.name === p.name) closeProcLogs();
      setStatus("removed " + p.name);
    } catch (err) {
      setStatus("remove " + p.name + ": " + err.message, true);
    }
    loadProcesses();
  });

  li.append(dot, meta, restart, stop, remove);
  updateProcItem(li, p);
  return li;
}

function updateProcItem(li, p) {
  const status = procStatus(p);
  li.classList.toggle("active", procLogs.name === p.name);
  li.title = (p.argv || []).join(" ") + (p.dir ? "\ncwd: " + p.dir : "") + "\nclick to view logs";
  const dot = li.querySelector(".proc-dot");
  if (dot) dot.className = "proc-dot " + status;
  const sub = li.querySelector(".proc-sub");
  if (sub) {
    const pid = p.running ? "pid " + p.pid : "exit " + p.exitCode;
    sub.textContent = status + " · " + pid + " · " + formatProcDuration(p.durationMs);
  }
  const stop = li.querySelector(".proc-stop");
  if (stop) stop.disabled = !p.running;
  const remove = li.querySelector(".proc-remove");
  if (remove) {
    remove.hidden = !!p.running;
    remove.disabled = !!p.running;
  }
}

let procLoadSeq = 0;

export async function loadProcesses() {
  const list = $("procList");
  if (!list) return null;
  const seq = ++procLoadSeq;
  try {
    const data = await api("/processes");
    if (seq !== procLoadSeq) return null;
    const procs = data.processes || [];
    hasRunningProcs = procs.some((p) => p.running);
    if (procs.length === 0) {
      list.innerHTML = "";
      const li = document.createElement("li");
      li.className = "proc-empty";
      li.textContent = "no background processes";
      list.appendChild(li);
      scheduleProcessPoll();
      return procs;
    }
    // Remove empty/unavailable placeholder if present.
    for (const empty of list.querySelectorAll(".proc-empty")) {
      empty.remove();
    }
    const existing = new Map();
    for (const el of list.querySelectorAll(".proc-item")) {
      existing.set(el.dataset.procName, el);
    }
    const seen = new Set();
    procs.forEach((p, idx) => {
      seen.add(p.name);
      let li = existing.get(p.name);
      if (li) {
        updateProcItem(li, p);
      } else {
        li = buildProcItem(p);
      }
      if (list.children[idx] !== li) {
        list.insertBefore(li, list.children[idx] || null);
      }
    });
    for (const [name, el] of existing) {
      if (!seen.has(name)) el.remove();
    }
    scheduleProcessPoll();
    return procs;
  } catch (err) {
    if (seq !== procLoadSeq) return null;
    hasRunningProcs = false;
    // The panel is optional; keep the editor usable if the endpoint fails.
    list.innerHTML = "";
    const li = document.createElement("li");
    li.className = "proc-empty";
    li.textContent = "unavailable: " + err.message;
    list.appendChild(li);
    scheduleProcessPoll();
    return null;
  }
}

export async function restartProcess(name, btn) {
  if (btn) btn.disabled = true;
  setStatus("restarting " + name + "…");
  try {
    await api("/processes/" + encodeURIComponent(name) + "/restart", { method: "POST", body: {} });
    setStatus("restarted " + name);
  } catch (err) {
    setStatus("restart " + name + ": " + err.message, true);
  }
  if (btn) btn.disabled = false;
  loadProcesses();
  if (procLogs.name === name) pollProcLogs();
}

export function openProcLogs(name) {
  procLogs.name = name;
  procLogs.after = 0;
  procLogs.pid = null;
  procLogs.lines = 0;
  $("procLogsName").textContent = name;
  $("procLogsMeta").textContent = "loading…";
  $("procLogsOutput").textContent = "";
  const modal = $("procLogsModal");
  if (!modal.open) modal.showModal();
  clearTimeout(procLogs.timer);
  procLogs.timer = null;
  pollProcLogs();
  loadProcesses();
}

export function closeProcLogs() {
  clearTimeout(procLogs.timer);
  procLogs.timer = null;
  procLogs.name = null;
  const modal = $("procLogsModal");
  if (modal.open) modal.close();
  loadProcesses();
}

function appendProcLines(lines) {
  if (!lines.length) return;
  const out = $("procLogsOutput");
  const atBottom = out.scrollHeight - out.scrollTop - out.clientHeight < 24;
  const frag = document.createDocumentFragment();
  for (const l of lines) {
    const row = document.createElement("span");
    row.className = "log-line" + (l.stream === "stderr" ? " stderr" : "");
    row.textContent = l.text + "\n";
    frag.appendChild(row);
  }
  out.appendChild(frag);
  procLogs.lines += lines.length;
  while (procLogs.lines > PROC_LOG_MAX_LINES && out.firstChild) {
    out.removeChild(out.firstChild);
    procLogs.lines--;
  }
  if ($("procLogsFollow").checked || atBottom) out.scrollTop = out.scrollHeight;
}

function noteProcLog(text) {
  appendProcLines([{ text: "── " + text + " ──", stream: "note" }]);
  const last = $("procLogsOutput").lastChild;
  if (last) last.className = "log-line note";
}

export async function pollProcLogs() {
  const name = procLogs.name;
  if (!name || document.hidden) return;
  const seq = (procLogs.pollSeq || 0) + 1;
  procLogs.pollSeq = seq;
  clearTimeout(procLogs.timer);
  procLogs.timer = null;
  let nextDelay = 0;
  try {
    const q = procLogs.after > 0 ? "?after=" + procLogs.after : "?tail=500";
    const data = await api("/processes/" + encodeURIComponent(name) + "/logs" + q);
    if (procLogs.name !== name || procLogs.pollSeq !== seq) return; // switched while waiting
    const p = data.process || {};
    const logs = data.logs || {};

    if (procLogs.pid !== null && p.pid !== procLogs.pid && procLogs.after > 0) {
      procLogs.pid = p.pid;
      procLogs.after = 0;
      $("procLogsOutput").textContent = "";
      procLogs.lines = 0;
      noteProcLog("restarted (pid " + p.pid + ")");
    } else {
      procLogs.pid = p.pid;
    }

    if (logs.truncated && procLogs.after === 0) noteProcLog("older lines dropped");
    appendProcLines(logs.lines || []);
    if (typeof logs.nextSeq === "number") procLogs.after = logs.nextSeq;

    const status = procStatus(p);
    $("procLogsDot").className = "proc-dot " + status;
    const pid = p.running ? "pid " + p.pid : "exit " + p.exitCode;
    $("procLogsMeta").textContent =
      status + " · " + pid + " · " + formatProcDuration(p.durationMs) + " · " + (p.argv || []).join(" ");
    $("btnProcLogsStop").disabled = !p.running || !!p.stopping;
    if (p.running) nextDelay = PROC_LOG_POLL_ACTIVE_MS;
  } catch (err) {
    if (procLogs.name === name && procLogs.pollSeq === seq) {
      $("procLogsMeta").textContent = "error: " + err.message;
      nextDelay = PROC_LOG_POLL_ERROR_MS;
    }
  } finally {
    if (procLogs.name === name && procLogs.pollSeq === seq && nextDelay > 0) {
      procLogs.timer = setTimeout(pollProcLogs, nextDelay);
    }
  }
}

export async function stopProcLogsProcess() {
  const name = procLogs.name;
  if (!name) return;
  $("btnProcLogsStop").disabled = true;
  try {
    await api("/processes/" + encodeURIComponent(name) + "/stop", { method: "POST", body: { wait: false } });
    setStatus("stopping " + name);
  } catch (err) {
    setStatus("stop " + name + ": " + err.message, true);
  }
  pollProcLogs();
  loadProcesses();
}

export async function stopAllProcesses() {
  if (!(await uiConfirm("Stop every background process?", { danger: true, okLabel: "Stop all" }))) return;
  try {
    await api("/processes/stop-all", {
      method: "POST",
      body: { graceSeconds: 3 },
    });
    setStatus("stopped all processes");
  } catch (err) {
    setStatus("stop all: " + err.message, true);
  }
  loadProcesses();
}

export async function clearExitedProcesses() {
  try {
    const data = await api("/processes/clear-exited", { method: "POST" });
    const removed = typeof data?.removed === "number" ? data.removed : 0;
    const procs = await loadProcesses();
    if (procLogs.name && procs && !procs.some((p) => p.name === procLogs.name)) {
      closeProcLogs();
    }
    setStatus("cleared " + removed + " exited process" + (removed === 1 ? "" : "es"));
  } catch (err) {
    setStatus("clear exited: " + err.message, true);
    loadProcesses();
  }
}

export function bindProcessListeners() {
  $("btnRefreshProc").addEventListener("click", loadProcesses);
  $("btnClearExitedProc").addEventListener("click", clearExitedProcesses);
  $("btnStopAllProc").addEventListener("click", stopAllProcesses);
  $("btnCloseProcLogs").addEventListener("click", closeProcLogs);
  $("procLogsModal").addEventListener("close", () => {
    if (procLogs.name) closeProcLogs();
  });
  $("btnProcLogsStop").addEventListener("click", stopProcLogsProcess);
  $("btnProcLogsRestart").addEventListener("click", () => {
    if (procLogs.name) restartProcess(procLogs.name, $("btnProcLogsRestart"));
  });
  $("btnProcLogsClear").addEventListener("click", () => {
    $("procLogsOutput").textContent = "";
    procLogs.lines = 0;
  });
}
