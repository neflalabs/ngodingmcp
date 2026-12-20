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
      searchResults.textContent = "no matches";
    } else {
      const frag = document.createDocumentFragment();
      for (const m of data.matches) {
        const row = document.createElement("div");
        row.className = "hit";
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
    setStatus(`${data.matches.length} match(es)`);
  } catch (err) {
    if (seq === searchSeq) setStatus(err.message, true);
  }
}

export const scheduleLiveSearch = debounce(runSearch, 250);

// --- Stats Modal ----------------------------------------------------------

let statsTimer = null;
let statsLoadSeq = 0;

export function openStatsModal() {
  $("statsModal").showModal();
  $("statsBody").textContent = "Fetching workspace stats…";
  loadStats();
}

// scheduleStatsRefresh reloads the stats while the modal is open, so it follows
// workspace changes live. A burst of changes (many edits in a row) is debounced
// into one request.
export function scheduleStatsRefresh() {
  if (!$("statsModal").open) return;
  clearTimeout(statsTimer);
  statsTimer = setTimeout(loadStats, 500);
}

// loadStats fetches /stats and renders it in place, without the "Fetching…"
// text, so a live refresh only changes the numbers. A response that arrives
// after a newer request was started is dropped.
export async function loadStats() {
  const body = $("statsBody");
  const seq = ++statsLoadSeq;
  try {
    const st = await api("/stats");
    if (seq !== statsLoadSeq || !$("statsModal").open) return;
    const num = (v) => Number(v) || 0;
    const totalLines = num(st.totalLines);
    const extEntries = Object.entries(st.byExtension || {}).sort(([extA, a], [extB, b]) => {
      const lineDiff = num(b.lines) - num(a.lines);
      if (lineDiff !== 0) return lineDiff;
      const byteDiff = num(b.bytes) - num(a.bytes);
      if (byteDiff !== 0) return byteDiff;
      return extA.localeCompare(extB);
    });
    let extRows = "";
    for (const [ext, e] of extEntries) {
      const lines = num(e.lines);
      const pct = totalLines > 0 ? Math.min(100, (lines / totalLines) * 100) : 0;
      extRows += `<tr>
        <td class="stats-ext-cell">
          <div class="stats-ext-row"><span>${escapeHtml(ext)}</span><span class="stats-pct">${pct.toFixed(1)}%</span></div>
          <div class="stats-bar"><span style="width:${pct.toFixed(1)}%"></span></div>
        </td>
        <td class="num">${num(e.files).toLocaleString()}</td>
        <td class="num">${lines.toLocaleString()}</td>
        <td class="num">${formatBytes(num(e.bytes))}</td>
      </tr>`;
    }
    let largestRows = "";
    for (const f of st.largestFiles || []) {
      const path = String(f.path || "");
      largestRows += `<tr>
        <td><button type="button" class="stats-file-link" data-path="${escapeHtml(path)}" title="Open ${escapeHtml(path)}">${escapeHtml(path)}</button></td>
        <td class="num">${num(f.lines).toLocaleString()} lines</td>
      </tr>`;
    }

    body.innerHTML = `
      <div class="stats-grid">
        <div class="stat-box"><div class="stat-val">${num(st.totalFiles).toLocaleString()}</div><div class="stat-lbl">Files</div></div>
        <div class="stat-box"><div class="stat-val">${totalLines.toLocaleString()}</div><div class="stat-lbl">Lines</div></div>
        <div class="stat-box"><div class="stat-val">${formatBytes(num(st.totalBytes))}</div><div class="stat-lbl">Size</div></div>
      </div>
      <div class="stats-section-title">Files By Extension</div>
      <div class="table-scroll">
      <table class="stats-table">
        <thead><tr><th>Extension</th><th class="num">Files</th><th class="num">Lines</th><th class="num">Size</th></tr></thead>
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
    for (const btn of body.querySelectorAll(".stats-file-link")) {
      btn.addEventListener("click", () => {
        const path = btn.dataset.path;
        if (!path) return;
        $("statsModal").close();
        ctx.openFile(path);
      });
    }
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

  resDiv.classList.remove("hidden");
  resDiv.textContent = "Processing…";

  try {
    const res = await api("/search-replace", {
      method: "POST",
      body: { pattern, replacement, glob, dryRun, maxFiles: 50 },
    });

    let msg = `<b>${dryRun ? "[DRY RUN] Would change" : "Changed"} ${Number(res.filesChanged) || 0} files (${Number(res.totalReplacements) || 0} replacements):</b><br>`;
    for (const f of res.files || []) {
      msg += `• ${escapeHtml(f.path)}: ${Number(f.replacements) || 0} replacements<br>`;
    }
    if (res.truncated) {
      msg += `<i>(Truncated at 50 files limit)</i><br>`;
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
        line.textContent = "✗ " + (f.name || "?") + ": " + f.error + (f.status === 409 ? " — tick 'overwrite' to replace it" : "");
      } else {
        okCount++;
        line.textContent = "✓ " + f.path + " (" + formatBytes(f.bytes) + ")";
      }
      resDiv.appendChild(line);
    }
    // Keep only the files that failed, so they can be retried.
    const failed = new Set(files.filter((f) => f.error).map((f) => f.name));
    upload.files = upload.files.filter((f) => failed.has(f.name));
    setStatus("uploaded " + okCount + " of " + files.length + " file(s)", okCount !== files.length);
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
  $("btnStats").addEventListener("click", openStatsModal);
  $("btnCloseStats").addEventListener("click", () => $("statsModal").close());

  $("btnSearchReplaceModal").addEventListener("click", openSearchReplaceModal);
  $("btnCloseSearchReplace").addEventListener("click", () => $("searchReplaceModal").close());
  $("btnSrDryRun").addEventListener("click", () => executeSearchReplace(true));
  $("btnSrExecute").addEventListener("click", async () => {
    if (await uiConfirm("Are you sure you want to replace across the workspace?", {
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
