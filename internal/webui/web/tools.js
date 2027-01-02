// tools.js — Content search, workspace stats modal, global search & replace,
// and file upload modal.

import { $, searchResults, debounce, state, escapeHtml, api, setStatus, formatBytes, ctx, iconEl, getActiveWorkspace } from "./core.js";
import { uiAlert, uiConfirm } from "./dialog.js";

// --- Search ---------------------------------------------------------------

let searchSeq = 0;

export async function runSearch() {
  const q = $("searchInput").value.trim();
  if (!q) {
    searchSeq++;
    searchResults.classList.add("hidden");
    searchResults.textContent = "";
    return;
  }
  const seq = ++searchSeq;
  const glob = $("globInput").value.trim();
  try {
    const data = await api(`/search?q=${encodeURIComponent(q)}&glob=${encodeURIComponent(glob)}`);
    if (seq !== searchSeq) return;
    searchResults.textContent = "";
    if (!data.matches.length) {
      searchResults.textContent = "No matches.";
    } else {
      const frag = document.createDocumentFragment();
      for (const m of data.matches) {
        const row = document.createElement("div");
        row.className = "hit";
        row.setAttribute("role", "button");
        row.tabIndex = -1;
        row.title = `${m.path}:${m.line}`;
        const b = document.createElement("b");
        b.textContent = `${m.path}:${m.line}`;
        row.append(b, document.createTextNode("  " + m.text.trim()));
        row.addEventListener("click", () => ctx.openFile(m.path, m.line));
        frag.appendChild(row);
      }
      searchResults.appendChild(frag);
    }
    searchResults.classList.remove("hidden");
    setStatus(`${data.matches.length} ${data.matches.length === 1 ? "match" : "matches"}`);
  } catch (err) {
    if (seq === searchSeq) {
      searchResults.classList.add("hidden");
      searchResults.textContent = "";
      setStatus(err.message, true);
    }
  }
}

export const scheduleLiveSearch = debounce(runSearch, 250);

export function refreshActiveSearchIfVisible() {
  const input = $("searchInput");
  if (!input || !input.value.trim()) return;
  if (!searchResults || searchResults.classList.contains("hidden")) return;
  scheduleLiveSearch();
}

// --- Stats Modal ----------------------------------------------------------

let statsTimer = null;
let statsLoadSeq = 0;
let lastStatsData = null;
let statsSort = { key: "lines", dir: "desc" };
let statsShowAllExt = false;

const STATS_DEFAULT_EXT_LIMIT = 6;

function splitStatsPath(p) {
  const s = String(p || "");
  const idx = s.lastIndexOf("/");
  if (idx === -1) return { dir: "", name: s };
  return { dir: s.slice(0, idx + 1), name: s.slice(idx + 1) };
}

function statsMetricValue(item, key) {
  const num = (v) => Number(v) || 0;
  return key === "bytes" ? num(item.bytes) : (key === "files" ? num(item.files) : num(item.lines));
}

function statsMetricLabel(val, key) {
  if (key === "bytes") return formatBytes(val);
  if (key === "files") return `${val.toLocaleString()} ${val === 1 ? "file" : "files"}`;
  return `${val.toLocaleString()} lines`;
}

let statsLastWorkspace = null;

export function openStatsModal() {
  statsShowAllExt = false;
  if (ctx.openWorkspacesModal) {
    ctx.openWorkspacesModal("stats");
  }
}

function renderStats(st) {
  const body = $("statsBody");
  if (!body || !st) return;
  const num = (v) => Number(v) || 0;
  const totalLines = num(st.totalLines);
  const totalFiles = num(st.totalFiles);
  const totalBytes = num(st.totalBytes);
  const metricKey = statsSort.key === "bytes" || statsSort.key === "files" ? statsSort.key : "lines";
  const pctBase = metricKey === "bytes" ? totalBytes : (metricKey === "files" ? totalFiles : totalLines);

  const extEntries = Object.entries(st.byExtension || {}).sort(([extA, a], [extB, b]) => {
    const valA = statsMetricValue(a, metricKey);
    const valB = statsMetricValue(b, metricKey);
    if (valA !== valB) return valB - valA;
    return extA.localeCompare(extB);
  });

  const extCount = extEntries.length;
  const avgLines = totalFiles > 0 ? Math.round(totalLines / totalFiles) : 0;
  const avgBytes = totalFiles > 0 ? Math.round(totalBytes / totalFiles) : 0;
  const topExtEntry = extEntries[0];
  const topExtName = topExtEntry ? topExtEntry[0] : "—";
  const topExtPct = topExtEntry && pctBase > 0
    ? (statsMetricValue(topExtEntry[1], metricKey) / pctBase) * 100
    : 0;
  const basisWord = metricKey === "bytes" ? "by size" : (metricKey === "files" ? "by files" : "by lines");

  let summaryText = "No files scanned in this workspace yet.";
  if (totalFiles > 0 && extEntries.length > 0) {
    const topParts = extEntries
      .slice(0, 3)
      .map(([ext, e]) => {
        const pct = pctBase > 0 ? (statsMetricValue(e, metricKey) / pctBase) * 100 : 0;
        return `<strong>${escapeHtml(ext)}</strong> (${pct >= 1 ? Math.round(pct) : pct.toFixed(1)}%)`;
      });
    const listText = topParts.length === 1
      ? topParts[0]
      : topParts.length === 2
        ? `${topParts[0]} and ${topParts[1]}`
        : `${topParts[0]}, ${topParts[1]}, and ${topParts[2]}`;
    summaryText = `Mostly ${listText} ${basisWord} · avg <strong>${avgLines.toLocaleString()}</strong> lines/file.`;
  }

  // Stacked composition bar (built via DOM + CSS classes so CSP never strips colors/widths)
  const topSegs = extEntries.slice(0, 5);
  const otherVal = extEntries.slice(5).reduce((sum, [, e]) => sum + statsMetricValue(e, metricKey), 0);
  const segSpecs = [];
  if (pctBase > 0) {
    topSegs.forEach(([ext, e], idx) => {
      const val = statsMetricValue(e, metricKey);
      const pct = (val / pctBase) * 100;
      if (pct < 0.4) return;
      segSpecs.push({ colorIdx: idx, val, title: `${ext} · ${pct.toFixed(1)}%` });
    });
    if (otherVal > 0) {
      const pct = (otherVal / pctBase) * 100;
      if (pct >= 0.4) {
        segSpecs.push({ colorIdx: 6, val: otherVal, title: `Other · ${pct.toFixed(1)}%` });
      }
    }
  }

  const hasMoreExt = extEntries.length > STATS_DEFAULT_EXT_LIMIT;
  const visibleExt = statsShowAllExt || !hasMoreExt
    ? extEntries
    : extEntries.slice(0, STATS_DEFAULT_EXT_LIMIT);

  let extListHtml = "";
  visibleExt.forEach(([ext, e], idx) => {
    const lines = num(e.lines);
    const bytes = num(e.bytes);
    const files = num(e.files);
    const val = statsMetricValue(e, metricKey);
    const pct = pctBase > 0 ? Math.min(100, (val / pctBase) * 100) : 0;
    const cIdx = idx < 5 ? idx : 6;
    const subParts = [];
    if (metricKey !== "files") subParts.push(`${files.toLocaleString()} ${files === 1 ? "file" : "files"}`);
    if (metricKey !== "lines") subParts.push(`${lines.toLocaleString()} lines`);
    if (metricKey !== "bytes") subParts.push(formatBytes(bytes));
    extListHtml += `
      <div class="stats-ext-item">
        <div class="stats-ext-top">
          <div class="stats-ext-id">
            <span class="stats-dot stats-c-${cIdx}" aria-hidden="true"></span>
            <span class="stats-ext-name">${escapeHtml(ext)}</span>
            <span class="stats-ext-pct">${pct.toFixed(1)}%</span>
          </div>
          <div class="stats-ext-right">
            <span class="stats-ext-primary">${escapeHtml(statsMetricLabel(val, metricKey))}</span>
            <span class="stats-ext-sub">${escapeHtml(subParts.join(" · "))}</span>
          </div>
        </div>
        <progress class="stats-bar stats-c-${cIdx}" value="${pct.toFixed(2)}" max="100" aria-label="${escapeHtml(ext)} ${pct.toFixed(1)}%"></progress>
      </div>`;
  });

  const largest = st.largestFiles || [];
  const maxFileLines = largest.reduce((m, f) => Math.max(m, num(f.lines)), 0);
  let largestHtml = "";
  for (const f of largest) {
    const path = String(f.path || "");
    const lines = num(f.lines);
    const pct = maxFileLines > 0 ? Math.max(4, Math.min(100, (lines / maxFileLines) * 100)) : 0;
    const { dir, name } = splitStatsPath(path);
    largestHtml += `
      <button type="button" class="stats-file-card stats-file-link" data-path="${escapeHtml(path)}">
        <div class="stats-file-top">
          <div class="stats-file-meta">
            <span class="stats-file-name">${escapeHtml(name || path)}</span>
            ${dir ? `<span class="stats-file-dir">${escapeHtml(dir)}</span>` : ""}
          </div>
          <span class="stats-file-lines">${lines.toLocaleString()} <small>lines</small></span>
        </div>
        <progress class="stats-bar stats-bar-file stats-c-0" value="${pct.toFixed(2)}" max="100" aria-hidden="true"></progress>
      </button>`;
  }

  const toggleBtn = hasMoreExt
    ? `<button type="button" class="ghost stats-more-btn" id="btnStatsToggleExt">${statsShowAllExt ? "Show top " + STATS_DEFAULT_EXT_LIMIT : "Show all (" + extEntries.length + ")"}</button>`
    : "";

  body.innerHTML = `
    <div class="stats-hero">
      <p class="stats-hero-summary">${summaryText}</p>
    </div>
    <div class="stats-grid">
      <div class="stat-box">
        <div class="stat-val">${totalFiles.toLocaleString()}</div>
        <div class="stat-lbl">Files</div>
        <div class="stat-sub">${extCount.toLocaleString()} ${extCount === 1 ? "type" : "types"}</div>
      </div>
      <div class="stat-box">
        <div class="stat-val">${totalLines.toLocaleString()}</div>
        <div class="stat-lbl">Lines</div>
        <div class="stat-sub">${avgLines.toLocaleString()} avg</div>
      </div>
      <div class="stat-box">
        <div class="stat-val">${formatBytes(totalBytes)}</div>
        <div class="stat-lbl">Size</div>
        <div class="stat-sub">${formatBytes(avgBytes)} avg</div>
      </div>
      <div class="stat-box">
        <div class="stat-val stat-val-mono">${escapeHtml(topExtName)}</div>
        <div class="stat-lbl">Top type</div>
        <div class="stat-sub">${topExtEntry ? `${topExtPct.toFixed(1)}% ${basisWord}` : "—"}</div>
      </div>
    </div>
    <div class="stats-section-head">
      <div class="stats-section-title">Composition</div>
      <div class="hub-segmented stats-metric-seg" role="group" aria-label="Breakdown metric">
        <button type="button" class="hub-seg-btn${metricKey === "lines" ? " is-active" : ""}" data-metric="lines" aria-pressed="${metricKey === "lines"}">Lines</button>
        <button type="button" class="hub-seg-btn${metricKey === "bytes" ? " is-active" : ""}" data-metric="bytes" aria-pressed="${metricKey === "bytes"}">Size</button>
        <button type="button" class="hub-seg-btn${metricKey === "files" ? " is-active" : ""}" data-metric="files" aria-pressed="${metricKey === "files"}">Files</button>
      </div>
    </div>
    ${segSpecs.length ? `<div class="stats-stacked-bar" id="statsStackedBar" aria-hidden="true"></div>` : ""}
    <div class="stats-ext-list">${extListHtml || `<div class="stats-empty">No extension breakdown available.</div>`}</div>
    ${toggleBtn ? `<div class="stats-more-wrap">${toggleBtn}</div>` : ""}
    <div class="stats-section-head stats-section-largest">
      <div class="stats-section-title">Largest files</div>
      <span class="stats-section-hint">${largest.length ? "Tap to open" : ""}</span>
    </div>
    <div class="stats-files-list">${largestHtml || `<div class="stats-empty">No files found.</div>`}</div>
  `;

  const stackedEl = $("statsStackedBar");
  if (stackedEl) {
    for (const seg of segSpecs) {
      const span = document.createElement("span");
      span.className = `stats-seg stats-c-${seg.colorIdx}`;
      span.title = seg.title;
      span.style.flexGrow = String(seg.val);
      stackedEl.appendChild(span);
    }
  }

  for (const btn of body.querySelectorAll(".stats-metric-seg .hub-seg-btn")) {
    btn.addEventListener("click", () => {
      const key = btn.dataset.metric;
      if (!key || statsSort.key === key) return;
      statsSort = { key, dir: "desc" };
      renderStats(lastStatsData);
    });
  }
  const moreBtn = $("btnStatsToggleExt");
  if (moreBtn) {
    moreBtn.addEventListener("click", () => {
      statsShowAllExt = !statsShowAllExt;
      renderStats(lastStatsData);
    });
  }
  for (const btn of body.querySelectorAll(".stats-file-link")) {
    btn.addEventListener("click", () => {
      const path = btn.dataset.path;
      if (!path) return;
      if ($("settingsModal") && $("settingsModal").open) $("settingsModal").close();
      if ($("workspacesModal") && $("workspacesModal").open) $("workspacesModal").close();
      ctx.openFile(path);
    });
  }
}

// scheduleStatsRefresh reloads the stats while the Workspaces modal's Stats tab
// is open, so it follows workspace changes live. A burst of changes (many edits
// in a row) is debounced into one request.
export function scheduleStatsRefresh() {
  if (!ctx.isStatsTabOpen()) return;
  clearTimeout(statsTimer);
  statsTimer = setTimeout(loadStats, 500);
}

// loadStats fetches /stats and renders it in place, without the "Fetching…"
// text, so a live refresh only changes the numbers. A response that arrives
// after a newer request was started is dropped.
export async function loadStats() {
  const body = $("statsBody");
  if (!body) return;
  const currentWs = getActiveWorkspace() || "";
  if (statsLastWorkspace !== currentWs) {
    statsLastWorkspace = currentWs;
    statsShowAllExt = false;
    lastStatsData = null;
    body.textContent = "Loading…";
  } else if (!lastStatsData) {
    body.textContent = "Loading…";
  }
  const seq = ++statsLoadSeq;
  try {
    const st = await api("/stats");
    if (seq !== statsLoadSeq || !ctx.isStatsTabOpen()) return;
    lastStatsData = st;
    renderStats(st);
  } catch (err) {
    if (seq !== statsLoadSeq) return;
    body.innerHTML = `<span class="err-text">Failed to load stats: ${escapeHtml(err.message)}</span>`;
  }
}

// --- Global Search & Replace Modal -----------------------------------------

export function openSearchReplaceModal() {
  $("srResults").classList.add("hidden");
  $("srResults").textContent = "";
  $("searchReplaceModal").showModal();
}

export async function executeSearchReplace(dryRun) {
  const pattern = $("srPattern").value.trim();
  const replacement = $("srReplacement").value;
  const glob = $("srGlob").value.trim();
  const resDiv = $("srResults");

  if (!pattern) {
    await uiAlert("Pattern is required", { title: "Search & Replace" });
    return;
  }
  if (executeSearchReplace.busy) return;
  executeSearchReplace.busy = true;
  const btnDry = $("btnSrDryRun");
  const btnExec = $("btnSrExecute");
  if (btnDry) btnDry.disabled = true;
  if (btnExec) btnExec.disabled = true;
  try {
    if (!dryRun && state.dirty) {
      const ok = await uiConfirm("Unsaved changes in " + state.currentPath + ". Replace and reload?", {
        danger: true,
        okLabel: "Replace",
      });
      if (!ok) return;
    }

    resDiv.classList.remove("hidden");
    resDiv.textContent = "Processing…";

    try {
      const res = await api("/search-replace", {
        method: "POST",
        body: { pattern, replacement, glob, dryRun, maxFiles: 50 },
      });

      const fc = Number(res.filesChanged) || 0;
      const rc = Number(res.totalReplacements) || 0;
      let msg = `<b>${dryRun ? "Dry run — would change" : "Changed"} ${fc} ${fc === 1 ? "file" : "files"} (${rc} ${rc === 1 ? "replacement" : "replacements"}):</b><br>`;
      for (const f of res.files || []) {
        const n = Number(f.replacements) || 0;
        msg += `• ${escapeHtml(f.path)}: ${n} ${n === 1 ? "replacement" : "replacements"}<br>`;
      }
      if (res.truncated) {
        msg += `<i>Truncated at 50 files.</i><br>`;
      }
      resDiv.innerHTML = msg;

      if (!dryRun) {
        await ctx.loadTree();
        if (state.currentPath) {
          await ctx.openFile(state.currentPath, null, { force: true, preserveScroll: true });
        }
      }
    } catch (err) {
      resDiv.innerHTML = `<span class="err-text">Error: ${escapeHtml(err.message)}</span>`;
    }
  } finally {
    executeSearchReplace.busy = false;
    if (btnDry) btnDry.disabled = false;
    if (btnExec) btnExec.disabled = false;
  }
}

// --- Upload ---------------------------------------------------------------

export const upload = { files: [], maxBytes: 20 * 1024 * 1024, busy: false };

export function openUploadModal() {
  // Default destination: the folder of the open file, else the root.
  if (!$("uploadDir").value && state.currentPath && state.currentPath.includes("/")) {
    $("uploadDir").value = state.currentPath.slice(0, state.currentPath.lastIndexOf("/"));
  }
  $("uploadHint").textContent = "max " + formatBytes(upload.maxBytes) + " per file";
  $("uploadModal").showModal();
}

export function addUploadFiles(fileList) {
  for (const f of fileList) {
    if (!upload.files.some((x) => x.name === f.name && x.size === f.size)) upload.files.push(f);
  }
  renderUploadList();
}

export function renderUploadList() {
  const list = $("uploadList");
  list.textContent = "";
  upload.files.forEach((f, i) => {
    const li = document.createElement("li");
    const name = document.createElement("span");
    name.textContent = f.name;
    const size = document.createElement("span");
    size.className = "upload-size" + (f.size > upload.maxBytes ? " upload-err" : "");
    size.textContent = formatBytes(f.size) + (f.size > upload.maxBytes ? " (too large)" : "");
    const rm = document.createElement("button");
    rm.className = "ghost";
    rm.appendChild(iconEl("x"));
    rm.title = "Remove";
    rm.addEventListener("click", () => {
      upload.files.splice(i, 1);
      renderUploadList();
    });
    li.append(name, size, rm);
    list.appendChild(li);
  });
  $("btnUploadSend").disabled = upload.busy || upload.files.length === 0;
}

export async function sendUpload() {
  if (upload.busy || upload.files.length === 0) return;
  const dir = $("uploadDir").value.trim() || ".";
  const overwrite = $("uploadOverwrite").checked;
  const form = new FormData();
  for (const f of upload.files) form.append("file", f, f.name);
  const resDiv = $("uploadResults");
  upload.busy = true;
  renderUploadList();
  resDiv.classList.remove("hidden");
  resDiv.textContent = "Uploading…";
  try {
    const qs = new URLSearchParams({ dir, overwrite: overwrite ? "true" : "false" });
    const activeWs = getActiveWorkspace();
    const headers = activeWs ? { "X-Workspace": activeWs } : {};
    const res = await fetch("/api/upload?" + qs, { method: "POST", body: form, credentials: "same-origin", headers });
    if (res.status === 401) {
      location.href = "/login";
      return;
    }
    const data = await res.json().catch(() => ({}));
    resDiv.textContent = "";
    const files = data.files || [];
    if (files.length === 0) {
      resDiv.textContent = data.error || res.statusText;
      resDiv.classList.add("upload-err");
      return;
    }
    resDiv.classList.remove("upload-err");
    let okCount = 0;
    for (const f of files) {
      const line = document.createElement("div");
      if (f.error) {
        line.className = "upload-err";
        line.textContent = "✗ " + (f.name || "?") + ": " + f.error + (f.status === 409 ? " (enable overwrite to replace)" : "");
      } else {
        okCount++;
        line.textContent = "✓ " + f.path + " (" + formatBytes(f.bytes) + ")";
      }
      resDiv.appendChild(line);
    }
    // Keep only the files that failed, so they can be retried.
    const failed = new Set(files.filter((f) => f.error).map((f) => f.name));
    upload.files = upload.files.filter((f) => failed.has(f.name));
    setStatus(`Uploaded ${okCount}/${files.length}`, okCount !== files.length);
    if (okCount > 0) await ctx.loadTree();
  } catch (err) {
    resDiv.textContent = err.message;
    resDiv.classList.add("upload-err");
  } finally {
    upload.busy = false;
    renderUploadList();
  }
}

export function bindToolsListeners() {
  const btnStatsRefresh = $("btnStatsRefresh");
  if (btnStatsRefresh) btnStatsRefresh.addEventListener("click", loadStats);

  $("btnSearchReplaceModal").addEventListener("click", openSearchReplaceModal);
  $("btnCloseSearchReplace").addEventListener("click", () => $("searchReplaceModal").close());
  $("btnSrDryRun").addEventListener("click", () => executeSearchReplace(true));
  $("btnSrExecute").addEventListener("click", async () => {
    if (await uiConfirm("Replace across workspace?", {
      danger: true,
      okLabel: "Replace",
    })) {
      await executeSearchReplace(false);
    }
  });

  $("btnUpload").addEventListener("click", openUploadModal);
  $("btnCloseUpload").addEventListener("click", () => $("uploadModal").close());
  $("btnUploadPick").addEventListener("click", () => $("uploadInput").click());
  $("uploadInput").addEventListener("change", () => {
    addUploadFiles($("uploadInput").files);
    $("uploadInput").value = "";
  });
  $("btnUploadSend").addEventListener("click", sendUpload);
  $("btnUploadClear").addEventListener("click", () => {
    upload.files = [];
    $("uploadResults").classList.add("hidden");
    renderUploadList();
  });

  const drop = $("uploadDrop");
  drop.addEventListener("keydown", (ev) => {
    if (ev.key === "Enter" || ev.key === " ") {
      ev.preventDefault();
      $("uploadInput").click();
    }
  });
  ["dragenter", "dragover"].forEach((t) =>
    drop.addEventListener(t, (ev) => {
      ev.preventDefault();
      drop.classList.add("over");
    })
  );
  ["dragleave", "dragend"].forEach((t) => drop.addEventListener(t, () => drop.classList.remove("over")));
  drop.addEventListener("drop", (ev) => {
    ev.preventDefault();
    drop.classList.remove("over");
    if (ev.dataTransfer && ev.dataTransfer.files) addUploadFiles(ev.dataTransfer.files);
  });

  $("searchInput").addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      scheduleLiveSearch.cancel();
      runSearch();
    }
  });
  $("searchInput").addEventListener("input", () => {
    if (!$("searchInput").value.trim()) {
      scheduleLiveSearch.cancel();
      searchSeq++;
      searchResults.classList.add("hidden");
      searchResults.textContent = "";
      return;
    }
    scheduleLiveSearch();
  });
  $("globInput").addEventListener("input", () => {
    if ($("searchInput").value.trim()) {
      scheduleLiveSearch();
    }
  });
}
