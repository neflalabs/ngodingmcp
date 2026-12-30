// tree.js — Workspace file tree rendering and file/folder CRUD actions.

import { treeEl, debounce, state, api, setStatus, ctx, iconEl } from "./core.js";
import { uiPrompt, uiConfirm } from "./dialog.js";
import { getTreeChangeBadge, clearTreeChangeBadge } from "./changes.js";

let treeLoadToken = 0;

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
  const data = await api("/tree?path=" + encodeURIComponent(dir));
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
    const label = document.createElement("span");
    label.className = "node-label";
    label.textContent = entry.name;
    row.appendChild(label);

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
      btnAddFile.title = "New file in this folder";
      btnAddFile.textContent = "+f";
      btnAddFile.addEventListener("click", async (ev) => {
        ev.stopPropagation();
        await newFileIn(entry.path);
      });
      actions.insertBefore(btnAddFile, btnCopy);
    }

    row.appendChild(actions);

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

export function movePath(oldPath, isDir) {
  return relocatePath(oldPath, isDir, {
    label: `Move ${isDir ? "folder" : "file"} to (relative path):`,
    title: "Move",
    placeholder: "target/folder/name",
    verb: "Moved",
  });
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
  const suggested = defaultCopyPath(oldPath, isDir);
  const to = await uiPrompt(`Copy ${isDir ? "folder" : "file"} to (relative path):`, suggested, {
    title: "Copy",
    placeholder: "target/folder/name",
  });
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
  const p = await uiPrompt("New file path (relative to workspace root):", "", { title: "New file", placeholder: "docs/notes.md" });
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
  const p = await uiPrompt("New folder path (relative to workspace root):", "", { title: "New folder", placeholder: "docs/assets" });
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
    setStatus("renamed");
  } catch (err) {
    setStatus(err.message, true);
  }
}

export async function deleteCurrent() {
  if (!state.currentPath) return;
  if (!(await uiConfirm(`Delete ${state.currentPath}?`, { danger: true, okLabel: "Delete" }))) return;
  try {
    await api("/file?path=" + encodeURIComponent(state.currentPath), { method: "DELETE" });
    ctx.dropTabs(state.currentPath, false);
    await loadTree();
    setStatus("deleted");
  } catch (err) {
    setStatus(err.message, true);
  }
}
