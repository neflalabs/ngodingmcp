// tree.js — Workspace file tree rendering and file/folder CRUD actions.

import { treeEl, debounce, state, api, setStatus, ctx, iconEl } from "./core.js";
import { uiPrompt, uiConfirm } from "./dialog.js";
import { getTreeChangeBadge, clearTreeChangeBadge } from "./changes.js";

let treeLoadToken = 0;
let actionSheetBound = false;
const LONG_PRESS_MS = 450;
const LONG_PRESS_MOVE_PX = 10;

function formatSize(bytes) {
  if (!Number.isFinite(bytes) || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) {
    const kb = bytes / 1024;
    return `${kb < 10 ? kb.toFixed(1) : Math.round(kb)} KB`;
  }
  if (bytes < 1024 * 1024 * 1024) {
    const mb = bytes / (1024 * 1024);
    return `${mb < 10 ? mb.toFixed(1) : Math.round(mb)} MB`;
  }
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GB`;
}

function formatEntryMeta(entry) {
  const sz = formatSize(entry.size || 0);
  if (entry.isDir) {
    const count = entry.fileCount || 0;
    const countLabel = entry.statsTruncated ? `${count}+` : String(count);
    const word = count === 1 && !entry.statsTruncated ? "file" : "files";
    return count > 0 || entry.size > 0 ? `${countLabel} ${word} · ${sz}` : "empty";
  }
  return sz;
}

function isCompactTreeUI() {
  return window.matchMedia && window.matchMedia("(hover: none), (pointer: coarse), (max-width: 720px)").matches;
}

function bindTreeActionSheet() {
  if (actionSheetBound) return;
  const dlg = document.getElementById("treeActionSheet");
  if (!dlg) return;
  actionSheetBound = true;
  const close = () => {
    if (dlg.open) dlg.close();
  };
  document.getElementById("treeActionSheetClose")?.addEventListener("click", close);
  document.getElementById("treeActionSheetCancel")?.addEventListener("click", close);
  dlg.addEventListener("click", (ev) => {
    if (ev.target === dlg) close();
  });
}

export function openTreeActionSheet(entry) {
  const dlg = document.getElementById("treeActionSheet");
  if (!dlg) return;
  bindTreeActionSheet();

  const titleEl = document.getElementById("treeActionSheetTitle");
  const pathEl = document.getElementById("treeActionSheetPath");
  const iconWrap = document.getElementById("treeActionSheetIcon");
  const listEl = document.getElementById("treeActionSheetList");
  if (!titleEl || !pathEl || !iconWrap || !listEl) return;

  titleEl.textContent = entry.name;
  const metaText = formatEntryMeta(entry);
  pathEl.textContent = metaText ? `${entry.path} · ${metaText}` : entry.path;
  iconWrap.innerHTML = "";
  iconWrap.classList.toggle("is-file", !entry.isDir);
  iconWrap.appendChild(iconEl(entry.isDir ? "folder" : "file"));

  listEl.innerHTML = "";
  const items = [];
  if (entry.isDir) {
    items.push({
      label: "New file here",
      icon: "filePlus",
      run: () => newFileIn(entry.path),
    });
  }
  items.push(
    {
      label: entry.isDir ? "Duplicate folder" : "Duplicate file",
      icon: "copy",
      run: () => copyPath(entry.path, entry.isDir),
    },
    {
      label: entry.isDir ? "Move folder" : "Move file",
      icon: "move",
      run: () => movePath(entry.path, entry.isDir),
    },
    {
      label: entry.isDir ? "Rename folder" : "Rename file",
      icon: "pencil",
      run: () => renamePath(entry.path, entry.isDir),
    },
    { sep: true },
    {
      label: entry.isDir ? "Delete folder" : "Delete file",
      icon: "x",
      danger: true,
      run: () => deletePath(entry.path, entry.isDir),
    },
  );

  for (const item of items) {
    if (item.sep) {
      const sep = document.createElement("div");
      sep.className = "action-sheet-sep";
      sep.setAttribute("role", "separator");
      listEl.appendChild(sep);
      continue;
    }
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "action-sheet-item" + (item.danger ? " is-danger" : "");
    btn.setAttribute("role", "menuitem");
    btn.appendChild(iconEl(item.icon));
    const txt = document.createElement("span");
    txt.textContent = item.label;
    btn.appendChild(txt);
    btn.addEventListener("click", async () => {
      if (dlg.open) dlg.close();
      await item.run();
    });
    listEl.appendChild(btn);
  }

  if (!dlg.open) dlg.showModal();
}

function attachLongPress(row, entry) {
  let timer = null;
  let startX = 0;
  let startY = 0;
  let suppressClick = false;

  const clearTimer = () => {
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    row.classList.remove("is-holding");
  };

  row.addEventListener("pointerdown", (ev) => {
    if (ev.pointerType !== "touch" && ev.pointerType !== "pen") return;
    if (ev.target.closest(".node-actions, .node-more-btn")) return;
    suppressClick = false;
    startX = ev.clientX;
    startY = ev.clientY;
    clearTimer();
    timer = setTimeout(() => {
      timer = null;
      suppressClick = true;
      row.classList.remove("is-holding");
      try {
        if (navigator.vibrate) navigator.vibrate(12);
      } catch (_) {}
      openTreeActionSheet(entry);
    }, LONG_PRESS_MS);
    row.classList.add("is-holding");
  });

  row.addEventListener("pointermove", (ev) => {
    if (timer === null) return;
    if (Math.hypot(ev.clientX - startX, ev.clientY - startY) > LONG_PRESS_MOVE_PX) {
      clearTimer();
    }
  });

  row.addEventListener("pointerup", clearTimer);
  row.addEventListener("pointercancel", clearTimer);

  row.addEventListener("click", (ev) => {
    if (suppressClick) {
      suppressClick = false;
      ev.preventDefault();
      ev.stopImmediatePropagation();
    }
  }, true);

  row.addEventListener("contextmenu", (ev) => {
    if (!isCompactTreeUI()) return;
    ev.preventDefault();
    clearTimer();
    openTreeActionSheet(entry);
  });
}

export async function loadTree() {
  const token = ++treeLoadToken;
  const prevScroll = treeEl.scrollTop;
  const frag = document.createDocumentFragment();
  try {
    await renderDir(frag, "", token);
    if (token !== treeLoadToken) return;
    treeEl.innerHTML = "";
    treeEl.appendChild(frag);
    treeEl.scrollTop = prevScroll;
    setStatus("workspace loaded");
  } catch (err) {
    if (token === treeLoadToken) setStatus(err.message, true);
  }
}

export const scheduleTreeRefresh = debounce(() => {
  loadTree();
}, 180);

export async function renderDir(parent, dir, token = treeLoadToken) {
  const data = await api("/tree?meta=1&path=" + encodeURIComponent(dir));
  if (token !== treeLoadToken) return;
  const expandedTasks = [];
  for (const entry of data.entries) {
    const li = document.createElement("li");
    li.setAttribute("role", "none");
    const row = document.createElement("div");
    row.className = "node " + (entry.isDir ? "dir" : "file");
    row.setAttribute("role", "treeitem");
    if (entry.isDir) {
      row.setAttribute("aria-expanded", state.expandedDirs.has(entry.path) ? "true" : "false");
    }
    row.tabIndex = 0;
    row.title = entry.path;

    if (entry.isDir) {
      row.appendChild(iconEl("chevron", "node-caret"));
      row.appendChild(iconEl("folder", "node-kind"));
    } else {
      row.appendChild(iconEl("file", "node-kind"));
    }
    const textWrap = document.createElement("span");
    textWrap.className = "node-text";
    const label = document.createElement("span");
    label.className = "node-label";
    label.textContent = entry.name;
    textWrap.appendChild(label);

    const meta = document.createElement("span");
    meta.className = "node-meta";
    meta.textContent = formatEntryMeta(entry);
    textWrap.appendChild(meta);

    row.appendChild(textWrap);

    if (!entry.isDir) {
      const chgBadge = getTreeChangeBadge(entry.path);
      if (chgBadge) {
        const b = document.createElement("span");
        b.className = `tree-badge tree-badge-${chgBadge}`;
        b.textContent = chgBadge;
        b.title = chgBadge === "N" ? "Created recently" : "Modified recently";
        row.appendChild(b);
      }
    }

    // Hover action buttons
    const actions = document.createElement("span");
    actions.className = "node-actions";

    const btnCopy = document.createElement("button");
    btnCopy.title = entry.isDir ? "Copy folder" : "Copy file";
    btnCopy.appendChild(iconEl("copy"));
    btnCopy.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      await copyPath(entry.path, entry.isDir);
    });

    const btnMove = document.createElement("button");
    btnMove.title = entry.isDir ? "Move folder" : "Move file";
    btnMove.appendChild(iconEl("move"));
    btnMove.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      await movePath(entry.path, entry.isDir);
    });

    const btnRename = document.createElement("button");
    btnRename.title = entry.isDir ? "Rename folder" : "Rename file";
    btnRename.appendChild(iconEl("pencil"));
    btnRename.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      await renamePath(entry.path, entry.isDir);
    });

    const btnDel = document.createElement("button");
    btnDel.className = "act-del";
    btnDel.title = entry.isDir ? "Delete folder" : "Delete file";
    btnDel.appendChild(iconEl("x"));
    btnDel.addEventListener("click", async (ev) => {
      ev.stopPropagation();
      await deletePath(entry.path, entry.isDir);
    });

    actions.append(btnCopy, btnMove, btnRename, btnDel);

    if (entry.isDir) {
      const btnAddFile = document.createElement("button");
      btnAddFile.title = "New file";
      btnAddFile.textContent = "+f";
      btnAddFile.addEventListener("click", async (ev) => {
        ev.stopPropagation();
        await newFileIn(entry.path);
      });
      actions.insertBefore(btnAddFile, btnCopy);
    }

    row.appendChild(actions);

    const btnMore = document.createElement("button");
    btnMore.type = "button";
    btnMore.className = "node-more-btn";
    btnMore.title = `Actions for ${entry.name}`;
    btnMore.setAttribute("aria-label", `Actions for ${entry.name}`);
    btnMore.appendChild(iconEl("moreVertical"));
    btnMore.addEventListener("click", (ev) => {
      ev.stopPropagation();
      openTreeActionSheet(entry);
    });
    row.appendChild(btnMore);

    attachLongPress(row, entry);

    if (entry.isDir) {
      const children = document.createElement("ul");
      const wasOpen = state.expandedDirs.has(entry.path);
      children.hidden = !wasOpen;
      if (wasOpen) {
        row.classList.add("open");
      }
      row.addEventListener("click", async (ev) => {
        ev.stopPropagation();
        if (children.hidden && !children.dataset.loaded && !children.dataset.loading) {
          children.dataset.loading = "1";
          try {
            await renderDir(children, entry.path, treeLoadToken);
            children.dataset.loaded = "1";
          } catch (err) {
            setStatus(err.message, true);
            return;
          } finally {
            delete children.dataset.loading;
          }
        }
        children.hidden = !children.hidden;
        row.classList.toggle("open", !children.hidden);
        row.setAttribute("aria-expanded", String(!children.hidden));
        if (children.hidden) {
          state.expandedDirs.delete(entry.path);
        } else {
          state.expandedDirs.add(entry.path);
        }
      });
      li.append(row, children);
      if (wasOpen) {
        expandedTasks.push(
          renderDir(children, entry.path, token)
            .then(() => {
              if (token === treeLoadToken) children.dataset.loaded = "1";
            })
            .catch(() => {
              // Directory may have been removed or become inaccessible; collapse it.
              if (token !== treeLoadToken) return;
              state.expandedDirs.delete(entry.path);
              children.hidden = true;
              row.classList.remove("open");
              row.setAttribute("aria-expanded", "false");
            }),
        );
      }
    } else {
      if (entry.path === state.currentPath) {
        row.classList.add("active");
        state.activeNode = row;
      }
      row.addEventListener("click", (ev) => {
        ev.stopPropagation();
        clearTreeChangeBadge(entry.path);
        const b = row.querySelector(".tree-badge");
        if (b) b.remove();
        ctx.openFile(entry.path);
      });
      li.append(row);
    }
    parent.appendChild(li);
  }
  if (expandedTasks.length) {
    await Promise.all(expandedTasks);
  }
}

export function remapExpandedDirs(oldPath, newPath) {
  const updated = new Set();
  for (const dir of state.expandedDirs) {
    if (dir === oldPath) {
      updated.add(newPath);
    } else if (dir.startsWith(oldPath + "/")) {
      updated.add(newPath + dir.slice(oldPath.length));
    } else {
      updated.add(dir);
    }
  }
  state.expandedDirs = updated;
}

export function pruneExpandedDirs(targetPath, isDir) {
  if (!isDir) return;
  for (const dir of Array.from(state.expandedDirs)) {
    if (dir === targetPath || dir.startsWith(targetPath + "/")) {
      state.expandedDirs.delete(dir);
    }
  }
}

async function relocatePath(oldPath, isDir, { label, title, placeholder, verb }) {
  const to = await uiPrompt(label, oldPath, placeholder ? { title, placeholder } : { title });
  if (!to || to === oldPath) return;
  try {
    const data = await api("/rename", {
      method: "POST",
      body: { from: oldPath, to },
    });
    if (isDir) remapExpandedDirs(oldPath, data.path);
    ctx.remapTabPaths(oldPath, data.path);
    await loadTree();
    setActiveNode(state.currentPath);
    setStatus(`${verb} to ${data.path}`);
  } catch (err) {
    setStatus(err.message, true);
  }
}

export function renamePath(oldPath, isDir) {
  return relocatePath(oldPath, isDir, {
    label: `Rename ${isDir ? "folder" : "file"}:`,
    title: "Rename",
    verb: "Renamed",
  });
}

function splitParentAndBase(p) {
  const slash = p.lastIndexOf("/");
  if (slash < 0) return { dir: "", base: p };
  return { dir: p.slice(0, slash), base: p.slice(slash + 1) };
}

function joinDestPath(dir, name) {
  const cleanName = name.trim().replace(/^\/+/, "");
  if (!cleanName) return dir;
  return dir ? `${dir}/${cleanName}` : cleanName;
}

function defaultCopyName(base, isDir) {
  if (isDir) return `${base}-copy`;
  const dot = base.lastIndexOf(".");
  if (dot > 0) return `${base.slice(0, dot)}-copy${base.slice(dot)}`;
  return `${base}-copy`;
}

function pickDestination({ mode, srcPath, isDir }) {
  const dlg = document.getElementById("destPickerModal");
  if (!dlg) {
    const suggested = mode === "copy" ? defaultCopyPath(srcPath, isDir) : srcPath;
    return uiPrompt(`${mode === "copy" ? "Copy" : "Move"} ${isDir ? "folder" : "file"} to:`, suggested, {
      title: mode === "copy" ? "Copy" : "Move",
      placeholder: "dir/name",
    });
  }

  const titleEl = document.getElementById("destPickerTitle");
  const srcEl = document.getElementById("destPickerSource");
  const upBtn = document.getElementById("destPickerUp");
  const crumbsEl = document.getElementById("destPickerBreadcrumbs");
  const mkdirBtn = document.getElementById("destPickerNewFolder");
  const listEl = document.getElementById("destPickerList");
  const nameInput = document.getElementById("destPickerName");
  const previewEl = document.getElementById("destPickerPreview");
  const errEl = document.getElementById("destPickerError");
  const okBtn = document.getElementById("destPickerOk");
  const cancelBtn = document.getElementById("destPickerCancel");
  const closeBtn = document.getElementById("destPickerClose");

  const { dir: startDir, base } = splitParentAndBase(srcPath);
  let curDir = startDir;
  let loadSeq = 0;

  titleEl.textContent = `${mode === "copy" ? "Copy" : "Move"} ${isDir ? "folder" : "file"}`;
  srcEl.textContent = srcPath;
  srcEl.title = srcPath;
  nameInput.value = mode === "copy" ? defaultCopyName(base, isDir) : base;
  okBtn.textContent = mode === "copy" ? "Copy here" : "Move here";

  const isInsideSelf = (dir) => isDir && (dir === srcPath || dir.startsWith(srcPath + "/"));

  const updatePreview = () => {
    const name = nameInput.value.trim();
    const target = joinDestPath(curDir, name);
    previewEl.textContent = target || "(choose a name)";
    previewEl.title = target;

    let msg = "";
    if (!name) {
      msg = "Enter a file or folder name.";
    } else if (name.includes("/") || name === "." || name === "..") {
      msg = "Use folders above to pick a directory (name only).";
    } else if (isInsideSelf(curDir)) {
      msg = "Cannot place a folder inside itself.";
    } else if (target === srcPath) {
      msg = mode === "copy" ? "Choose a different folder or name." : "";
    }
    errEl.textContent = msg;
    errEl.classList.toggle("hidden", !msg);
    okBtn.disabled = Boolean(msg) || (mode === "move" && target === srcPath);
  };

  const renderCrumbs = () => {
    crumbsEl.innerHTML = "";
    const parts = curDir ? curDir.split("/") : [];
    const makeCrumb = (label, target, isCurrent) => {
      const btn = document.createElement("button");
      btn.type = "button";
      btn.className = "dest-picker-crumb" + (isCurrent ? " is-current" : "");
      btn.textContent = label;
      btn.addEventListener("click", () => {
        if (target !== curDir) loadFolder(target);
      });
      return btn;
    };
    crumbsEl.appendChild(makeCrumb("Root", "", parts.length === 0));
    let acc = "";
    parts.forEach((part, idx) => {
      const sep = document.createElement("span");
      sep.className = "dest-picker-crumb-sep";
      sep.textContent = "/";
      crumbsEl.appendChild(sep);
      acc = acc ? `${acc}/${part}` : part;
      crumbsEl.appendChild(makeCrumb(part, acc, idx === parts.length - 1));
    });
    crumbsEl.scrollLeft = crumbsEl.scrollWidth;
    upBtn.disabled = curDir === "";
  };

  const loadFolder = async (dir) => {
    const seq = ++loadSeq;
    curDir = dir;
    renderCrumbs();
    updatePreview();
    listEl.innerHTML = '<div class="dest-picker-empty">Loading folders…</div>';
    try {
      const data = await api("/tree?path=" + encodeURIComponent(dir));
      if (seq !== loadSeq) return;
      const dirs = (data.entries || []).filter((e) => e.isDir);
      listEl.innerHTML = "";
      if (dirs.length === 0) {
        listEl.innerHTML = '<div class="dest-picker-empty">No subfolders here</div>';
        return;
      }
      for (const entry of dirs) {
        const row = document.createElement("button");
        row.type = "button";
        row.className = "dest-picker-row";
        row.setAttribute("role", "option");
        const selfBlocked = isInsideSelf(entry.path);
        row.disabled = selfBlocked;
        row.appendChild(iconEl("folder"));
        const nameEl = document.createElement("span");
        nameEl.className = "dest-picker-row-name";
        nameEl.textContent = entry.name;
        row.appendChild(nameEl);
        if (selfBlocked) {
          const tag = document.createElement("span");
          tag.className = "dest-picker-row-tag";
          tag.textContent = "source";
          row.appendChild(tag);
        }
        row.addEventListener("click", () => {
          if (!selfBlocked) loadFolder(entry.path);
        });
        listEl.appendChild(row);
      }
    } catch (err) {
      if (seq !== loadSeq) return;
      listEl.innerHTML = "";
      const empty = document.createElement("div");
      empty.className = "dest-picker-empty";
      empty.textContent = err.message || "Failed to load folders";
      listEl.appendChild(empty);
    }
  };

  return new Promise((resolve) => {
    let settled = false;
    const finish = (val) => {
      if (settled) return;
      settled = true;
      upBtn.removeEventListener("click", onUp);
      mkdirBtn.removeEventListener("click", onMkdir);
      nameInput.removeEventListener("input", updatePreview);
      nameInput.removeEventListener("keydown", onKeydown);
      okBtn.removeEventListener("click", onOk);
      cancelBtn.removeEventListener("click", onCancel);
      closeBtn.removeEventListener("click", onCancel);
      dlg.removeEventListener("close", onCancel);
      dlg.removeEventListener("click", onBackdrop);
      if (dlg.open) dlg.close();
      resolve(val);
    };

    const onUp = () => {
      if (!curDir) return;
      const slash = curDir.lastIndexOf("/");
      loadFolder(slash >= 0 ? curDir.slice(0, slash) : "");
    };
    const onMkdir = async () => {
      const folderName = await uiPrompt(
        `New folder inside "${curDir || "Root"}":`,
        "",
        { title: "New folder", placeholder: "folder-name" },
      );
      if (!folderName) return;
      const targetDir = joinDestPath(curDir, folderName);
      try {
        await api("/mkdir", { method: "POST", body: { path: targetDir } });
        await loadFolder(targetDir);
        setStatus("folder created");
      } catch (err) {
        errEl.textContent = err.message;
        errEl.classList.remove("hidden");
      }
    };
    const onOk = () => {
      updatePreview();
      if (okBtn.disabled) return;
      finish(joinDestPath(curDir, nameInput.value));
    };
    const onCancel = () => finish(null);
    const onBackdrop = (ev) => {
      if (ev.target === dlg) finish(null);
    };
    const onKeydown = (ev) => {
      if (ev.key === "Enter") {
        ev.preventDefault();
        onOk();
      }
    };

    upBtn.addEventListener("click", onUp);
    mkdirBtn.addEventListener("click", onMkdir);
    nameInput.addEventListener("input", updatePreview);
    nameInput.addEventListener("keydown", onKeydown);
    okBtn.addEventListener("click", onOk);
    cancelBtn.addEventListener("click", onCancel);
    closeBtn.addEventListener("click", onCancel);
    dlg.addEventListener("close", onCancel);
    dlg.addEventListener("click", onBackdrop);

    dlg.showModal();
    loadFolder(curDir);
  });
}

export async function movePath(oldPath, isDir) {
  const to = await pickDestination({ mode: "move", srcPath: oldPath, isDir });
  if (!to || to === oldPath) return;
  try {
    const data = await api("/rename", {
      method: "POST",
      body: { from: oldPath, to },
    });
    if (isDir) remapExpandedDirs(oldPath, data.path);
    ctx.remapTabPaths(oldPath, data.path);
    await loadTree();
    setActiveNode(state.currentPath);
    setStatus(`Moved to ${data.path}`);
  } catch (err) {
    setStatus(err.message, true);
  }
}

function defaultCopyPath(srcPath, isDir) {
  const slash = srcPath.lastIndexOf("/");
  const dir = slash >= 0 ? srcPath.slice(0, slash + 1) : "";
  const base = slash >= 0 ? srcPath.slice(slash + 1) : srcPath;
  if (isDir) return `${dir}${base}-copy`;
  const dot = base.lastIndexOf(".");
  if (dot > 0) return `${dir}${base.slice(0, dot)}-copy${base.slice(dot)}`;
  return `${dir}${base}-copy`;
}

export async function copyPath(oldPath, isDir) {
  const to = await pickDestination({ mode: "copy", srcPath: oldPath, isDir });
  if (!to || to === oldPath) return;
  try {
    const data = await api("/copy", {
      method: "POST",
      body: { from: oldPath, to },
    });
    await loadTree();
    setActiveNode(state.currentPath);
    setStatus(`Copied to ${data.path}`);
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function deletePath(targetPath, isDir) {
  const promptMsg = isDir
    ? `Delete folder "${targetPath}" and all its contents?`
    : `Delete file "${targetPath}"?`;
  if (!(await uiConfirm(promptMsg, { danger: true, okLabel: "Delete" }))) return;

  try {
    await api(`/file?path=${encodeURIComponent(targetPath)}&recursive=${isDir ? "1" : "0"}`, {
      method: "DELETE",
    });
    pruneExpandedDirs(targetPath, isDir);
    ctx.dropTabs(targetPath, isDir);
    await loadTree();
    setStatus(`Deleted ${targetPath}`);
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function newFileIn(dirPath) {
  const name = await uiPrompt(`New file inside "${dirPath}":`, "", { title: "New file", placeholder: "name.ext" });
  if (!name) return;
  const p = dirPath.replace(/\/+$/, "") + "/" + name.replace(/^\/+/, "");
  try {
    const data = await api("/file", { method: "PUT", body: { path: p, content: "" } });
    state.expandedDirs.add(dirPath);
    await loadTree();
    await ctx.openFile(data.path);
  } catch (err) {
    setStatus(err.message, true);
  }
}

export function setActiveNode(path) {
  if (state.activeNode) state.activeNode.classList.remove("active");
  state.activeNode = null;
  for (const el of treeEl.querySelectorAll(".node.file")) {
    if (el.title === path) {
      el.classList.add("active");
      state.activeNode = el;
      break;
    }
  }
}

// --- Top-level Tree / Current File Actions --------------------------------

export async function newFile() {
  const p = await uiPrompt("New file path:", "", { title: "New file", placeholder: "docs/notes.md" });
  if (!p) return;
  try {
    const data = await api("/file", { method: "PUT", body: { path: p, content: "" } });
    await loadTree();
    await ctx.openFile(data.path);
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function newFolder() {
  const p = await uiPrompt("New folder path:", "", { title: "New folder", placeholder: "docs/assets" });
  if (!p) return;
  try {
    await api("/mkdir", { method: "POST", body: { path: p } });
    await loadTree();
    setStatus("folder created");
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function renameCurrent() {
  if (!state.currentPath) return;
  const oldPath = state.currentPath;
  const to = await uiPrompt("Rename to:", oldPath, { title: "Rename" });
  if (!to || to === oldPath) return;
  try {
    const data = await api("/rename", {
      method: "POST",
      body: { from: oldPath, to },
    });
    // Preserve dirty state if the editor has unsaved buffer edits.
    ctx.remapTabPaths(oldPath, data.path);
    await loadTree();
    setActiveNode(state.currentPath);
    setStatus(`Renamed to ${data.path}`);
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function deleteCurrent() {
  if (!state.currentPath) return;
  if (!(await uiConfirm(`Delete ${state.currentPath}?`, { danger: true, okLabel: "Delete" }))) return;
  try {
    const deletedPath = state.currentPath;
    await api("/file?path=" + encodeURIComponent(deletedPath), { method: "DELETE" });
    ctx.dropTabs(deletedPath, false);
    await loadTree();
    setStatus(`Deleted ${deletedPath}`);
  } catch (err) {
    setStatus(err.message, true);
  }
}
