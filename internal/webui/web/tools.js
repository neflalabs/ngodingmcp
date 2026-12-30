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

  const extEntries = Object.entries(st.byExtension || {}).sort(([extA, a], [extB, b]) => {
    const dir = statsSort.dir === "asc" ? 1 : -1;
    if (statsSort.key === "ext") {
      return dir * extA.localeCompare(extB);
    }
    const valA = num(a[statsSort.key]);
    const valB = num(b[statsSort.key]);
    if (valA !== valB) return dir * (valA - valB);
    return extA.localeCompare(extB);
  });

  const hasMoreExt = extEntries.length > STATS_DEFAULT_EXT_LIMIT;
  const visibleExt = statsShowAllExt || !hasMoreExt
    ? extEntries
    : extEntries.slice(0, STATS_DEFAULT_EXT_LIMIT);

  let extRows = "";
  for (const [ext, e] of visibleExt) {
    const lines = num(e.lines);
    const bytes = num(e.bytes);
    const files = num(e.files);
    const pctBase = statsSort.key === "bytes" ? totalBytes : (statsSort.key === "files" ? totalFiles : totalLines);
    const pctVal = statsSort.key === "bytes" ? bytes : (statsSort.key === "files" ? files : lines);
    const pct = pctBase > 0 ? Math.min(100, (pctVal / pctBase) * 100) : 0;
    extRows += `<tr>
      <td class="stats-ext-cell">
        <div class="stats-ext-row"><span>${escapeHtml(ext)}</span><span class="stats-pct">${pct.toFixed(1)}%</span></div>
        <progress class="stats-bar" value="${pct.toFixed(2)}" max="100" aria-label="${escapeHtml(ext)} ${pct.toFixed(1)}%"></progress>
      </td>
      <td class="num">${files.toLocaleString()}</td>
      <td class="num">${lines.toLocaleString()}</td>
      <td class="num">${formatBytes(bytes)}</td>
    </tr>`;
  }

  let largestRows = "";
  for (const f of st.largestFiles || []) {
    const path = String(f.path || "");
    const { dir, name } = splitStatsPath(path);
    largestRows += `<tr>
      <td>
        <button type="button" class="stats-file-link" data-path="${escapeHtml(path)}">
          <span class="stats-file-name">${escapeHtml(name || path)}</span>
          ${dir ? `<span class="stats-file-dir">${escapeHtml(dir)}</span>` : ""}
        </button>
      </td>
      <td class="num">${num(f.lines).toLocaleString()} lines</td>
    </tr>`;
  }

  const sortArrow = (key) => (statsSort.key === key ? (statsSort.dir === "asc" ? " ▴" : " ▾") : "");
  const toggleBtn = hasMoreExt
    ? `<button type="button" class="ghost stats-more-btn" id="btnStatsToggleExt">${statsShowAllExt ? "Show top " + STATS_DEFAULT_EXT_LIMIT : "Show all (" + extEntries.length + ")"}</button>`
    : "";

  body.innerHTML = `
    <div class="stats-grid">
      <div class="stat-box"><div class="stat-val">${totalFiles.toLocaleString()}</div><div class="stat-lbl">Files</div></div>
      <div class="stat-box"><div class="stat-val">${totalLines.toLocaleString()}</div><div class="stat-lbl">Lines</div></div>
      <div class="stat-box"><div class="stat-val">${formatBytes(totalBytes)}</div><div class="stat-lbl">Size</div></div>
    </div>
    <div class="stats-section-head">
      <div class="stats-section-title">Files by extension</div>
      ${toggleBtn}
    </div>
    <div class="table-scroll">
    <table class="stats-table">
      <thead><tr>
        <th><button type="button" class="stats-sort-btn${statsSort.key === "ext" ? " is-active" : ""}" data-sort="ext">Extension${sortArrow("ext")}</button></th>
        <th class="num"><button type="button" class="stats-sort-btn${statsSort.key === "files" ? " is-active" : ""}" data-sort="files">Files${sortArrow("files")}</button></th>
        <th class="num"><button type="button" class="stats-sort-btn${statsSort.key === "lines" ? " is-active" : ""}" data-sort="lines">Lines${sortArrow("lines")}</button></th>
        <th class="num"><button type="button" class="stats-sort-btn${statsSort.key === "bytes" ? " is-active" : ""}" data-sort="bytes">Size${sortArrow("bytes")}</button></th>
      </tr></thead>
      <tbody>${extRows}</tbody>
    </table>
    </div>
    <div class="stats-section-title">Largest Files</div>
    <div class="table-scroll">
    <table class="stats-table">
      <thead><tr><th>Path</th><th class="num">Lines</th></tr></thead>
      <tbody>${largestRows}</tbody>
    </table>
    </div>
  `;

  for (const btn of body.querySelectorAll(".stats-sort-btn")) {
    btn.addEventListener("click", () => {
      const key = btn.dataset.sort;
      if (!key) return;
      if (statsSort.key === key) {
        statsSort.dir = statsSort.dir === "desc" ? "asc" : "desc";
      } else {
        statsSort.key = key;
        statsSort.dir = key === "ext" ? "asc" : "desc";
      }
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
