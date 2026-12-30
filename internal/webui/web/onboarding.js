(() => {
  const STEPS = ["Welcome", "Server Token", "Workspace", "Domain & Security", "Review"];
  const MASCOT_SRC = "/static/ngodingmcp-mascot.svg";

  // Remove one-time bootstrap token from the browser address bar immediately.
  const url = new URL(window.location.href);
  const bootstrapParam = url.searchParams.get("bootstrap") || "";
  if (bootstrapParam) {
    url.searchParams.delete("bootstrap");
    window.history.replaceState({}, document.title, url.pathname + url.search + url.hash);
  }

  const state = {
    step: 1,
    version: "",
    tokenMode: "keep",
    generatedToken: "",
    customToken: "",
    customTokenConfirm: "",
    showCustomToken: false,
    revealReviewToken: false,
    root: "",
    createRootIfMissing: true,
    wsRootInput: "",
    workspaceRoots: [],
    publicURL: "",
    oauth: true,
    allowSensitive: false,
    lockScripts: false,
    hasRestarter: false,
    error: "",
    warning: "",
  };

  const $ = (id) => document.getElementById(id);

  function esc(str) {
    return String(str).replace(/[&<>"']/g, (c) => ({
      "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;",
    }[c]));
  }

  function showToast(msg) {
    const t = $("obToast");
    t.textContent = msg;
    t.classList.add("show");
    clearTimeout(t._tm);
    t._tm = setTimeout(() => t.classList.remove("show"), 2000);
  }

  function copyText(text) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(() => showToast("Token copied")).catch(() => fallbackCopy(text));
      return;
    }
    fallbackCopy(text);
  }

  function fallbackCopy(text) {
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    try {
      document.execCommand("copy");
      showToast("Token copied");
    } catch {
      showToast("Could not copy token");
    }
    ta.remove();
  }

  function activeToken() {
    return state.tokenMode === "keep" ? state.generatedToken : state.customToken.trim();
  }

  function maskToken(tok) {
    if (!tok) return "(generated on save)";
    if (tok.length <= 10) return "•".repeat(tok.length);
    return tok.slice(0, 6) + "••••••••••••" + tok.slice(-4);
  }

  function tokenStrength(tok) {
    let score = 0;
    if (tok.length >= 12) score++;
    if (tok.length >= 20) score++;
    if (/[a-z]/.test(tok) && /[A-Z]/.test(tok)) score++;
    if (/[0-9]/.test(tok)) score++;
    if (/[^a-zA-Z0-9]/.test(tok)) score++;
    const pct = Math.min(100, Math.round((score / 5) * 100));
    if (tok.length < 12) return { pct: Math.max(12, pct), color: "var(--danger)", label: "Too short (min 12)" };
    if (score <= 2) return { pct, color: "var(--warning)", label: "Fair" };
    if (score <= 3) return { pct, color: "var(--accent-2)", label: "Good" };
    return { pct, color: "var(--success)", label: "Strong" };
  }

  function validateStep(step) {
    if (step === 2 && state.tokenMode === "custom") {
      const tok = state.customToken.trim();
      if (tok.length < 12) return "Custom token must be at least 12 characters.";
      if (/\s/.test(tok)) return "Custom token cannot contain whitespace.";
      if (tok !== state.customTokenConfirm.trim()) return "Token confirmation does not match.";
    }
    if (step === 3 && !state.root.trim()) {
      return "Workspace root directory is required.";
    }
    if (step === 4 && state.publicURL.trim()) {
      try {
        const u = new URL(state.publicURL.trim());
        if (u.protocol !== "http:" && u.protocol !== "https:") {
          return "Public URL must start with http:// or https://";
        }
      } catch {
        return "Enter a valid URL (for example, https://mcp.example.com).";
      }
    }
    return "";
  }

  function renderStepper() {
    const show = typeof state.step === "number";
    $("obStepperWrap").classList.toggle("ob-hidden", !show);
    if (!show) return;
    $("obStepper").innerHTML = STEPS.map((name, i) => {
      const n = i + 1;
      const cls = n === state.step ? "current" : n < state.step ? "done" : "";
      return `<button type="button" class="ob-seg ${cls}" data-jump="${n}" title="${name}" aria-label="Go to step ${n}: ${name}"></button>`;
    }).join("");
    $("obStepLabel").textContent = `Step ${state.step} of ${STEPS.length}`;
    $("obStepName").textContent = STEPS[state.step - 1];
    $("obStepper").querySelectorAll("[data-jump]").forEach((btn) => {
      btn.addEventListener("click", () => {
        const target = Number(btn.dataset.jump);
        if (target < state.step) {
          state.error = "";
          state.step = target;
          render();
        }
      });
    });
  }

  function renderNavFoot() {
    const foot = $("obFoot");
    foot.classList.remove("ob-hidden");
    foot.innerHTML = `
      <button type="button" id="obBack">Back</button>
      <button type="button" class="primary" id="obNext">Continue</button>
    `;
    $("obBack").addEventListener("click", () => {
      state.error = "";
      state.step = Math.max(1, state.step - 1);
      render();
    });
    $("obNext").addEventListener("click", () => {
      const err = validateStep(state.step);
      if (err) {
        state.error = err;
        render();
        return;
      }
      state.error = "";
      state.step = Math.min(5, state.step + 1);
      render();
    });
  }

  function render() {
    renderStepper();
    const body = $("obBody");
    const foot = $("obFoot");
    foot.classList.remove("ob-hidden");

    if (state.step === 1) {
      body.innerHTML = `
        <div class="ob-welcome">
          <img class="ob-mascot-hero" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="168" height="168">
          <h1>Welcome to NgodingMCP</h1>
          <p>Let's finish setting up your server in under a minute. Configure your login token, workspace folder, optional domain, and basic security defaults.</p>
          <div class="ob-chips">
            <span class="badge">One-time setup</span>
            <span class="badge">Safe defaults</span>
            <span class="badge">Atomic config save</span>
          </div>
        </div>
      `;
      foot.innerHTML = `
        <span class="ob-foot-note">Takes less than a minute</span>
        <button type="button" class="primary" id="obStart">Get started</button>
      `;
      $("obStart").addEventListener("click", () => {
        state.step = 2;
        render();
      });
      return;
    }

    if (state.step === 2) {
      const errHtml = state.error ? `<div class="ob-banner err">${esc(state.error)}</div>` : "";
      const tokStr = tokenStrength(state.customToken);
      body.innerHTML = `
        <div class="ob-intro">
          <img class="ob-mascot-avatar" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="54" height="54">
          <div>
            <h2>Server Login Token</h2>
            <p>Used to sign into this Web UI and authenticate MCP clients.</p>
          </div>
        </div>
        ${errHtml}
        <div class="ob-choices">
          <button type="button" class="ob-choice ${state.tokenMode === "keep" ? "selected" : ""}" data-tokmode="keep">
            <span class="ob-radio"></span>
            <div>
              <div class="ob-choice-title">Keep generated secure token <span class="ob-rec">Recommended</span></div>
              <div class="ob-choice-desc">Generated securely during first install.</div>
            </div>
          </button>
          <button type="button" class="ob-choice ${state.tokenMode === "custom" ? "selected" : ""}" data-tokmode="custom">
            <span class="ob-radio"></span>
            <div>
              <div class="ob-choice-title">Set a custom token</div>
              <div class="ob-choice-desc">Choose your own passphrase (minimum 12 characters, no spaces).</div>
            </div>
          </button>
        </div>
        ${state.tokenMode === "keep" ? `
          <div class="ob-field">
            <label>Generated token <span class="ob-opt">Synced with env file</span></label>
            <div class="ob-token-box">
              <div class="ob-token-val">${esc(state.generatedToken || "Will be generated automatically on save")}</div>
              ${state.generatedToken ? `<button type="button" id="obCopyTok">Copy</button>` : ""}
            </div>
            <div class="ob-hint">Save this somewhere safe. You can also view or rotate it later in Settings.</div>
          </div>
        ` : `
          <div class="ob-field">
            <label for="obCustomTok">Custom token</label>
            <div class="ob-row">
              <input id="obCustomTok" type="${state.showCustomToken ? "text" : "password"}" placeholder="min. 12 characters" value="${esc(state.customToken)}" autocomplete="new-password">
              <button type="button" id="obToggleShow">${state.showCustomToken ? "Hide" : "Show"}</button>
            </div>
            <div class="ob-strength">
              <div class="ob-strength-track"><div class="ob-strength-fill" id="obStrFill"></div></div>
              <span id="obStrLabel">${state.customToken ? tokStr.label : "Min 12 chars"}</span>
            </div>
          </div>
          <div class="ob-field">
            <label for="obCustomTokConf">Confirm token</label>
            <input id="obCustomTokConf" type="${state.showCustomToken ? "text" : "password"}" placeholder="re-enter token" value="${esc(state.customTokenConfirm)}" autocomplete="new-password">
          </div>
        `}
      `;
      body.querySelectorAll("[data-tokmode]").forEach((btn) => {
        btn.addEventListener("click", () => {
          state.tokenMode = btn.dataset.tokmode;
          state.error = "";
          render();
        });
      });
      if ($("obCopyTok")) $("obCopyTok").addEventListener("click", () => copyText(state.generatedToken));
      if ($("obToggleShow")) $("obToggleShow").addEventListener("click", () => {
        state.showCustomToken = !state.showCustomToken;
        render();
      });
      if ($("obStrFill")) {
        $("obStrFill").style.width = (state.customToken ? tokStr.pct : 0) + "%";
        $("obStrFill").style.background = tokStr.color;
      }
      if ($("obCustomTok")) $("obCustomTok").addEventListener("input", (e) => {
        state.customToken = e.target.value;
        const s = tokenStrength(state.customToken);
        $("obStrFill").style.width = (state.customToken ? s.pct : 0) + "%";
        $("obStrFill").style.background = s.color;
        $("obStrLabel").textContent = state.customToken ? s.label : "Min 12 chars";
      });
      if ($("obCustomTokConf")) $("obCustomTokConf").addEventListener("input", (e) => {
        state.customTokenConfirm = e.target.value;
      });
      renderNavFoot();
      return;
    }

    if (state.step === 3) {
      const errHtml = state.error ? `<div class="ob-banner err">${esc(state.error)}</div>` : "";
      const pills = state.workspaceRoots.map((p, i) => `
        <span class="ob-pill">${esc(p)}<button type="button" data-rmws="${i}" title="Remove">x</button></span>
      `).join("");
      body.innerHTML = `
        <div class="ob-intro">
          <img class="ob-mascot-avatar" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="54" height="54">
          <div>
            <h2>Workspace Folder</h2>
            <p>AI tools stay locked inside the workspace root you pick here.</p>
          </div>
        </div>
        ${errHtml}
        <div class="ob-field">
          <label for="obRoot">Default workspace root</label>
          <input id="obRoot" type="text" value="${esc(state.root)}" placeholder="/path/to/workspace">
          <label class="ob-check">
            <input type="checkbox" id="obCreateRoot" ${state.createRootIfMissing ? "checked" : ""}>
            <span>Create directory automatically if it does not exist yet</span>
          </label>
        </div>
        <div class="ob-field">
          <label for="obWsRoot">Workspace discovery roots <span class="ob-opt">Optional</span></label>
          <div class="ob-row">
            <input id="obWsRoot" type="text" value="${esc(state.wsRootInput)}" placeholder="/home/user/projects">
            <button type="button" id="obAddWs">Add</button>
          </div>
          <div class="ob-hint">Subfolders inside these directories can be switched or registered as workspaces.</div>
          ${pills ? `<div class="ob-pills">${pills}</div>` : ""}
        </div>
      `;
      $("obRoot").addEventListener("input", (e) => { state.root = e.target.value; });
      $("obCreateRoot").addEventListener("change", (e) => { state.createRootIfMissing = e.target.checked; });
      $("obWsRoot").addEventListener("input", (e) => { state.wsRootInput = e.target.value; });
      const addWs = () => {
        const v = state.wsRootInput.trim();
        if (!v) return;
        if (!state.workspaceRoots.includes(v)) state.workspaceRoots.push(v);
        state.wsRootInput = "";
        render();
      };
      $("obAddWs").addEventListener("click", addWs);
      $("obWsRoot").addEventListener("keydown", (e) => {
        if (e.key === "Enter") {
          e.preventDefault();
          addWs();
        }
      });
      body.querySelectorAll("[data-rmws]").forEach((btn) => {
        btn.addEventListener("click", () => {
          state.workspaceRoots.splice(Number(btn.dataset.rmws), 1);
          render();
        });
      });
      renderNavFoot();
      return;
    }

    if (state.step === 4) {
      const errHtml = state.error ? `<div class="ob-banner err">${esc(state.error)}</div>` : "";
      body.innerHTML = `
        <div class="ob-intro">
          <img class="ob-mascot-avatar" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="54" height="54">
          <div>
            <h2>Domain &amp; Basic Security</h2>
            <p>Optional public domain for reverse proxies, plus safe baseline toggles.</p>
          </div>
        </div>
        ${errHtml}
        <div class="ob-field">
          <label for="obPubUrl">Public URL <span class="ob-opt">Optional</span></label>
          <input id="obPubUrl" type="url" value="${esc(state.publicURL)}" placeholder="https://mcp.example.com">
          <div class="ob-hint">Set this only if NgodingMCP sits behind a domain, tunnel, or reverse proxy.</div>
        </div>
        <div class="ob-toggles">
          <div class="ob-toggle-item">
            <div>
              <div class="ob-t-title">Enable OAuth 2.1</div>
              <div class="ob-t-desc">Allows MCP clients to connect via DCR + PKCE in addition to token auth.</div>
            </div>
            <label class="ob-switch"><input type="checkbox" id="obOauth" ${state.oauth ? "checked" : ""}><span class="ob-slider"></span></label>
          </div>
          <div class="ob-toggle-item">
            <div>
              <div class="ob-t-title">Allow sensitive files</div>
              <div class="ob-t-desc">Off by default to keep <code>.env</code>, private keys, and <code>.git</code> blocked.</div>
            </div>
            <label class="ob-switch"><input type="checkbox" id="obSens" ${state.allowSensitive ? "checked" : ""}><span class="ob-slider"></span></label>
          </div>
          <div class="ob-toggle-item">
            <div>
              <div class="ob-t-title">Lock scripts</div>
              <div class="ob-t-desc">Prevents AI edits to <code>Makefile</code>, CI hooks, and startup scripts.</div>
            </div>
            <label class="ob-switch"><input type="checkbox" id="obLock" ${state.lockScripts ? "checked" : ""}><span class="ob-slider"></span></label>
          </div>
        </div>
      `;
      $("obPubUrl").addEventListener("input", (e) => { state.publicURL = e.target.value; });
      $("obOauth").addEventListener("change", (e) => { state.oauth = e.target.checked; });
      $("obSens").addEventListener("change", (e) => { state.allowSensitive = e.target.checked; });
      $("obLock").addEventListener("change", (e) => { state.lockScripts = e.target.checked; });
      renderNavFoot();
      return;
    }

    if (state.step === 5) {
      const errHtml = state.error ? `<div class="ob-banner err">${esc(state.error)}</div>` : "";
      const tok = activeToken();
      const pub = state.publicURL.trim() || "Local only";
      const wsExtra = state.workspaceRoots.length ? ` (+${state.workspaceRoots.length} discovery)` : "";
      body.innerHTML = `
        <div class="ob-intro">
          <img class="ob-mascot-avatar" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="54" height="54">
          <div>
            <h2>Review &amp; Finish</h2>
            <p>Once saved, onboarding closes permanently and will not show again.</p>
          </div>
        </div>
        ${errHtml}
        <div class="ob-review">
          <div class="ob-review-row">
            <span class="ob-review-k">Server Token</span>
            <span class="ob-review-v">
              <span>${esc(state.revealReviewToken ? tok : maskToken(tok))}</span>
              ${tok ? `<button type="button" id="obRevTok">${state.revealReviewToken ? "Hide" : "Show"}</button>` : ""}
            </span>
          </div>
          <div class="ob-review-row">
            <span class="ob-review-k">Workspace Root</span>
            <span class="ob-review-v">${esc(state.root.trim() + wsExtra)}</span>
          </div>
          <div class="ob-review-row">
            <span class="ob-review-k">Public URL</span>
            <span class="ob-review-v">${esc(pub)}</span>
          </div>
          <div class="ob-review-row">
            <span class="ob-review-k">OAuth 2.1</span>
            <span class="ob-review-v"><span class="badge">${state.oauth ? "Enabled" : "Disabled"}</span></span>
          </div>
          <div class="ob-review-row">
            <span class="ob-review-k">Sensitive Files</span>
            <span class="ob-review-v"><span class="badge">${state.allowSensitive ? "Allowed" : "Blocked"}</span></span>
          </div>
          <div class="ob-review-row">
            <span class="ob-review-k">Lock Scripts</span>
            <span class="ob-review-v"><span class="badge">${state.lockScripts ? "Locked" : "Unlocked"}</span></span>
          </div>
        </div>
        ${!state.hasRestarter ? `<div class="ob-banner warn ob-banner-bottom">Running without systemd. You may need to restart the process manually for workspace root, OAuth, or public URL changes.</div>` : ""}
      `;
      if ($("obRevTok")) $("obRevTok").addEventListener("click", () => {
        state.revealReviewToken = !state.revealReviewToken;
        render();
      });
      foot.innerHTML = `
        <button type="button" id="obBack">Back</button>
        <button type="button" class="primary" id="obSave">Save &amp; Open Web UI</button>
      `;
      $("obBack").addEventListener("click", () => {
        state.error = "";
        state.step = 4;
        render();
      });
      $("obSave").addEventListener("click", submitOnboarding);
      return;
    }

    if (state.step === "applying") {
      foot.classList.add("ob-hidden");
      body.innerHTML = `
        <div class="ob-applying">
          <img class="ob-mascot-avatar" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="54" height="54">
          <h2 class="ob-apply-title">Applying settings...</h2>
          <p id="obApplyMsg" class="ob-apply-msg">Saving configuration atomically...</p>
          <div class="ob-progress"><div class="ob-progress-fill" id="obApplyBar"></div></div>
        </div>
      `;
      return;
    }

    if (state.step === "done") {
      body.innerHTML = `
        <div class="ob-welcome">
          <img class="ob-mascot-hero" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="168" height="168">
          <h1>You're all set!</h1>
          <p>Your configuration is saved and ready.</p>
          ${state.warning ? `<div class="ob-banner warn ob-banner-left">${esc(state.warning)}</div>` : `<div class="ob-banner ok ob-banner-left">Onboarding completed cleanly.</div>`}
        </div>
      `;
      foot.innerHTML = `
        <span class="ob-foot-note">onboarded: true</span>
        <button type="button" class="primary" id="obOpen">Open Web UI</button>
      `;
      $("obOpen").addEventListener("click", () => {
        window.location.href = "/";
      });
    }
  }

  async function pollUntilReady() {
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 500));
      try {
        const res = await fetch("/api/onboarding/status", { cache: "no-store" });
        if (res.ok) {
          const data = await res.json();
          if (data.onboarded) return true;
        }
      } catch {
        // Server is restarting; keep polling until deadline.
      }
    }
    return false;
  }

  async function submitOnboarding() {
    state.error = "";
    state.step = "applying";
    render();
    try {
      const headers = { "Content-Type": "application/json" };
      if (bootstrapParam) headers["X-Bootstrap-Token"] = bootstrapParam;
      const res = await fetch("/api/onboarding/complete", {
        method: "POST",
        headers,
        body: JSON.stringify({
          tokenMode: state.tokenMode,
          customToken: state.tokenMode === "custom" ? state.customToken.trim() : "",
          root: state.root.trim(),
          createRootIfMissing: state.createRootIfMissing,
          workspaceRoots: state.workspaceRoots,
          publicUrl: state.publicURL.trim(),
          oauth: state.oauth,
          allowSensitive: state.allowSensitive,
          lockScripts: state.lockScripts,
        }),
      });
      const data = await res.json().catch(() => ({}));
      if (!res.ok) {
        state.error = data.error || `Setup failed (HTTP ${res.status}).`;
        state.step = 5;
        render();
        return;
      }
      if (data.restartRequired && data.restarted) {
        const msg = $("obApplyMsg");
        const bar = $("obApplyBar");
        if (msg) msg.textContent = "Restarting service and waiting for health check...";
        if (bar) bar.style.width = "82%";
        const ok = await pollUntilReady();
        if (ok) {
          window.location.href = "/";
          return;
        }
        state.warning = "Settings saved. Service restart is taking longer than expected; check `ngodingmcp logs` or reload shortly.";
        state.step = "done";
        render();
        return;
      }
      if (data.warning) {
        state.warning = data.warning;
        state.step = "done";
        render();
        return;
      }
      window.location.href = "/";
    } catch {
      state.error = "Network error while saving settings. Please try again.";
      state.step = 5;
      render();
    }
  }

  function renderPairing(errMsg) {
    $("obStepperWrap").classList.add("ob-hidden");
    const foot = $("obFoot");
    foot.classList.remove("ob-hidden");
    const errHtml = errMsg ? `<div class="ob-banner err">${esc(errMsg)}</div>` : "";
    $("obBody").innerHTML = `
      <div class="ob-intro">
        <img class="ob-mascot-avatar" src="${MASCOT_SRC}" alt="NgodingMCP Mascot" width="54" height="54">
        <div>
          <h2>Enter Pairing PIN</h2>
          <p>Type the 6-digit PIN printed in your terminal when you ran <code>ngodingmcp -d --lan</code>.</p>
        </div>
      </div>
      ${errHtml}
      <form class="ob-pin-form" id="obPinForm" autocomplete="off">
        <label for="obPinInput" class="ob-opt">6-digit pairing PIN</label>
        <input id="obPinInput" class="ob-pin-input" type="text" inputmode="numeric" pattern="[0-9]{6}" maxlength="6" placeholder="000000" autocomplete="one-time-code" required>
      </form>
      <div class="ob-hint">Re-run <code>ngodingmcp -d --lan</code> on the server if you need a fresh PIN.</div>
    `;
    foot.innerHTML = `
      <span class="ob-foot-note">Protected setup</span>
      <button type="button" class="primary" id="obPinSubmit">Unlock Setup</button>
    `;
    const input = $("obPinInput");
    const btn = $("obPinSubmit");
    const form = $("obPinForm");
    if (input) {
      input.focus();
      input.addEventListener("input", () => {
        input.value = input.value.replace(/\D/g, "").slice(0, 6);
      });
    }
    const submit = async () => {
      const pin = (input ? input.value : "").trim();
      if (!/^\d{6}$/.test(pin)) {
        renderPairing("Enter the 6-digit numeric pairing PIN.");
        return;
      }
      if (btn) btn.disabled = true;
      try {
        const res = await fetch("/api/onboarding/pair", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ pin }),
        });
        const data = await res.json().catch(() => ({}));
        if (!res.ok) {
          renderPairing(data.error || `Pairing failed (HTTP ${res.status}).`);
          return;
        }
        await init();
      } catch {
        renderPairing("Network error while verifying PIN. Please try again.");
      }
    };
    if (btn) btn.addEventListener("click", submit);
    if (form) form.addEventListener("submit", (e) => {
      e.preventDefault();
      submit();
    });
  }

  async function init() {
    try {
      const headers = {};
      if (bootstrapParam) headers["X-Bootstrap-Token"] = bootstrapParam;
      const res = await fetch("/api/onboarding/status", { headers, cache: "no-store" });
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}`);
      }
      const data = await res.json();
      if (!data.needsOnboarding) {
        window.location.href = "/";
        return;
      }
      state.version = data.version || "setup";
      $("obVersion").textContent = state.version;
      if (!data.authorized) {
        if (data.pairingRequired) {
          renderPairing("");
          return;
        }
        $("obBody").innerHTML = `<div class="ob-banner err">This onboarding page is only accessible from localhost or with a valid bootstrap token.</div>`;
        return;
      }
      state.generatedToken = data.generatedToken || "";
      state.root = data.defaultRoot || "";
      state.workspaceRoots = Array.isArray(data.workspaceRoots) ? data.workspaceRoots : [];
      state.publicURL = data.publicUrl || "";
      state.oauth = data.oauth !== false;
      state.allowSensitive = Boolean(data.allowSensitive);
      state.lockScripts = Boolean(data.lockScripts);
      state.hasRestarter = Boolean(data.hasRestarter);
      render();
    } catch {
      $("obBody").innerHTML = `<div class="ob-banner err">Could not load onboarding status. Refresh the page and try again.</div>`;
    }
  }

  init();
})();
