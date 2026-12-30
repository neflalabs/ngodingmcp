// dialog.js — Dialog UI untuk menggantikan prompt/confirm/alert bawaan browser.
// Satu <dialog id="uiDialog"> dipakai ulang; hasilnya dikembalikan sebagai Promise.

import { $ } from "./core.js";

let pending = null;
let bound = false;

function cancelValue(kind) {
  return kind === "prompt" ? null : false;
}

function finish(value) {
  if (!pending) return;
  const current = pending;
  pending = null;
  const dlg = $("uiDialog");
  if (dlg && dlg.open) dlg.close();
  current.resolve(value);
}

// show menampilkan dialog dan menunggu jawaban. kind: "prompt" | "confirm" | "alert".
function show(kind, message, options = {}) {
  const dlg = $("uiDialog");
  if (!dlg) return Promise.resolve(cancelValue(kind));
  bindUIDialog();

  // Kalau ada dialog yang masih menggantung, batalkan dulu sebelum pakai ulang.
  if (pending) finish(cancelValue(pending.kind));

  return new Promise((resolve) => {
    pending = { kind, resolve };
    $("uiDialogTitle").textContent = options.title || (kind === "prompt" ? "Input" : kind === "alert" ? "Notice" : "Confirm");
    $("uiDialogMessage").textContent = String(message ?? "");
    const input = $("uiDialogInput");
    const wantsInput = kind === "prompt";
    input.classList.toggle("hidden", !wantsInput);
    input.value = wantsInput ? String(options.value ?? "") : "";
    input.placeholder = options.placeholder || "";
    input.setAttribute("aria-label", options.title || (kind === "prompt" ? "Input" : "Value"));
    const ok = $("uiDialogOk");
    const cancel = $("uiDialogCancel");
    ok.textContent = options.okLabel || "OK";
    ok.classList.toggle("danger", !!options.danger);
    ok.classList.toggle("solid", !!options.danger);
    ok.classList.toggle("primary", !options.danger);
    cancel.classList.toggle("hidden", kind === "alert");
    dlg.showModal();
    if (wantsInput) {
      input.focus();
      input.select();
    } else if (options.danger && kind !== "alert") {
      cancel.focus();
    } else {
      ok.focus();
    }
  });
}

export function uiPrompt(message, value = "", options = {}) {
  return show("prompt", message, { ...options, value });
}

export function uiConfirm(message, options = {}) {
  return show("confirm", message, options);
}

export function uiAlert(message, options = {}) {
  return show("alert", message, options);
}

export function bindUIDialog() {
  if (bound) return;
  bound = true;
  const dlg = $("uiDialog");
  if (!dlg) return;

  $("uiDialogOk").addEventListener("click", () => {
    if (!pending) return;
    finish(pending.kind === "prompt" ? $("uiDialogInput").value : true);
  });
  $("uiDialogCancel").addEventListener("click", () => {
    if (pending) finish(cancelValue(pending.kind));
  });
  $("uiDialogClose").addEventListener("click", () => {
    if (pending) finish(cancelValue(pending.kind));
  });
  $("uiDialogInput").addEventListener("keydown", (ev) => {
    if (ev.key === "Enter") {
      ev.preventDefault();
      $("uiDialogOk").click();
    }
  });
  // Escape atau close() dari kode lain membatalkan dialog.
  dlg.addEventListener("close", () => {
    if (pending) finish(cancelValue(pending.kind));
  });
  // Klik langsung pada backdrop <dialog> membatalkan dialog.
  dlg.addEventListener("click", (ev) => {
    if (ev.target === dlg && pending) finish(cancelValue(pending.kind));
  });
}
