// components/confirm-button.js — Two-step inline confirmation button without modal interruption.
// Click once to arm confirmation; click again within timeoutMs to execute onConfirm().

export function createInlineConfirmButton({
  label,
  confirmLabel = "Confirm?",
  className = "ghost",
  danger = true,
  timeoutMs = 3500,
  title = "",
  onConfirm,
} = {}) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = `${className} ui-confirm-btn`.trim();
  if (title) btn.title = title;
  btn.textContent = label;

  let armed = false;
  let timer = null;
  const hasBaseDanger = btn.classList.contains("danger");
  const hasBaseSolid = btn.classList.contains("solid");

  function reset() {
    armed = false;
    if (timer) {
      clearTimeout(timer);
      timer = null;
    }
    btn.textContent = label;
    btn.classList.remove("is-armed");
    if (!hasBaseDanger) btn.classList.remove("danger");
    if (!hasBaseSolid) btn.classList.remove("solid");
    btn.setAttribute("aria-pressed", "false");
  }

  btn.addEventListener("click", async (e) => {
    e.stopPropagation();
    if (btn.disabled) return;
    if (!armed) {
      armed = true;
      btn.textContent = confirmLabel;
      btn.classList.add("is-armed");
      if (danger) btn.classList.add("danger", "solid");
      btn.setAttribute("aria-pressed", "true");
      timer = setTimeout(reset, timeoutMs);
      return;
    }
    reset();
    if (typeof onConfirm === "function") {
      await onConfirm();
    }
  });

  btn.addEventListener("blur", () => {
    if (armed) reset();
  });

  btn.addEventListener("keydown", (e) => {
    if (e.key === "Escape" && armed) {
      e.preventDefault();
      e.stopPropagation();
      reset();
    }
  });

  return { el: btn, reset };
}
