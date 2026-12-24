// login.js — menampilkan error, masking instan tanpa flash karakter, toggle visibility token, dan state submit.
(function () {
  "use strict";

  const token = document.getElementById("token");
  const toggle = document.getElementById("btnToggleToken");
  const useTextSecurity =
    typeof CSS !== "undefined" &&
    typeof CSS.supports === "function" &&
    CSS.supports("-webkit-text-security", "disc");

  let revealed = false;
  function applyMask() {
    if (!token) return;
    if (revealed) {
      token.type = "text";
      token.classList.remove("is-masked");
    } else if (useTextSecurity) {
      token.type = "text";
      token.classList.add("is-masked");
    } else {
      token.type = "password";
      token.classList.remove("is-masked");
    }
  }

  applyMask();

  const errorEl = document.getElementById("error");
  const initialError = new URLSearchParams(location.search).get("error") === "1";

  if (initialError) {
    if (errorEl) errorEl.classList.add("visible");
    if (token) {
      token.focus();
      token.select();
    }
  }

  if (toggle && token) {
    toggle.addEventListener("click", () => {
      revealed = !revealed;
      applyMask();
      const use = toggle.querySelector("use");
      if (use) use.setAttribute("href", revealed ? "#i-eyeOff" : "#i-eye");
      const label = revealed ? "Hide token" : "Show token";
      toggle.title = label;
      toggle.setAttribute("aria-label", label);
      toggle.setAttribute("aria-pressed", String(revealed));
      token.focus();
    });
  }

  // Form POST via fetch agar animasi sukses (aliran data besar) dan error (jalur merah)
  // sempat terlihat sebelum navigasi.
  const form = document.getElementById("loginForm");
  const submit = document.getElementById("btnSignIn");
  const flashbangEl = document.getElementById("loginFlashbang");
  const LOGIN_FLASHBANG_KEY = "ngodingmcp-login-flashbang";
  const FLASHBANG_DURATION_MS = 1850;
  function isLoginFlashbangEnabled() {
    try {
      return localStorage.getItem(LOGIN_FLASHBANG_KEY) !== "0";
    } catch (_) {
      return true;
    }
  }
  let triggerBurst = () => {};
  let playSuccessFlow = (cb) => cb();
  let setLoginVisualState = () => {};
  let submitting = false;

  if (form && submit) {
    form.addEventListener("submit", async (e) => {
      e.preventDefault();
      if (submitting) return;
      submitting = true;
      submit.disabled = true;
      submit.classList.add("busy");
      submit.textContent = "Signing in…";
      if (errorEl) errorEl.classList.remove("visible");
      setLoginVisualState("idle");
      triggerBurst();

      const resetSubmit = () => {
        submitting = false;
        submit.disabled = false;
        submit.classList.remove("busy");
        submit.textContent = "Sign in";
      };

      try {
        const res = await fetch(form.action, {
          method: "POST",
          body: new URLSearchParams(new FormData(form)),
          credentials: "same-origin",
          redirect: "follow",
        });

        let finalUrl = null;
        try {
          finalUrl = new URL(res.url || "/", location.href);
        } catch (_) {
          finalUrl = null;
        }
        const isLoginError =
          !res.ok ||
          (finalUrl && finalUrl.pathname === "/login" && finalUrl.searchParams.get("error") === "1");

        if (isLoginError) {
          setLoginVisualState("error");
          if (errorEl) {
            errorEl.textContent =
              res.status === 429
                ? "Too many failed logins. Try again in a minute."
                : res.status >= 500
                ? "Server error while signing in. Try again."
                : res.status === 400
                ? "Invalid request. Reload the page and try again."
                : "Invalid token. Try again.";
            errorEl.classList.remove("visible");
            void errorEl.offsetWidth;
            errorEl.classList.add("visible");
          }
          resetSubmit();
          if (token) {
            token.focus();
            token.select();
          }
          return;
        }

        const target = finalUrl ? finalUrl.href : "/";
        submit.textContent = "Access granted…";
        playSuccessFlow(() => {
          window.location.assign(target);
        });
      } catch (_) {
        // Fallback ke submit normal jika fetch gagal.
        resetSubmit();
        form.submit();
      }
    });
  }

  // PCB Routing background animation (flat, ringan, pause saat tab tersembunyi).
  const canvas = document.getElementById("loginBgCanvas");
  if (canvas && canvas.getContext) {
    const ctx = canvas.getContext("2d");
    const reducedMotion =
      typeof window.matchMedia === "function" &&
      window.matchMedia("(prefers-reduced-motion: reduce)").matches;

    let width = 0;
    let height = 0;
    let dpr = 1;
    let rafId = 0;
    let lastTs = 0;
    let burst = 0;
    let visualState = initialError ? "error" : "idle"; // "idle" | "success" | "error"
    let successProgress = 0;
    let successDoneCb = null;
    const SUCCESS_DURATION = 1.45; // detik — cukup pelan agar aliran data besar jelas terlihat
    let traces = [];
    let packets = [];
    const ripples = [];
    const mouse = { x: -9999, y: -9999, active: false };
    let palette = readPalette();

    function hexToRgb(hex, fallback) {
      const m = /^#?([a-f\d]{2})([a-f\d]{2})([a-f\d]{2})$/i.exec((hex || "").trim());
      if (!m) return fallback;
      return `${parseInt(m[1], 16)}, ${parseInt(m[2], 16)}, ${parseInt(m[3], 16)}`;
    }

    function readPalette() {
      const cs = getComputedStyle(document.documentElement);
      const isLight = document.documentElement.getAttribute("data-theme") === "light";
      const accentHex = cs.getPropertyValue("--accent").trim() || (isLight ? "#2f6f66" : "#5eead4");
      const borderHex = cs.getPropertyValue("--border").trim() || (isLight ? "#dcd5ca" : "#2a313c");
      const dangerHex = cs.getPropertyValue("--danger").trim() || (isLight ? "#dc2626" : "#f87171");
      const accentRgb = hexToRgb(accentHex, isLight ? "47, 111, 102" : "94, 234, 212");
      const borderRgb = hexToRgb(borderHex, isLight ? "220, 213, 202" : "42, 49, 60");
      const dangerRgb = hexToRgb(dangerHex, isLight ? "220, 38, 38" : "248, 113, 113");
      return {
        accent: accentHex,
        accentRgb,
        danger: dangerHex,
        dangerRgb,
        line: `rgba(${borderRgb}, ${isLight ? 0.85 : 0.72})`,
        lineStrong: `rgba(${borderRgb}, ${isLight ? 1 : 0.95})`,
        node: `rgba(${borderRgb}, ${isLight ? 0.95 : 0.9})`,
        hoverLine: `rgba(${accentRgb}, ${isLight ? 0.24 : 0.22})`,
        providerLine: `rgba(${accentRgb}, ${isLight ? 0.42 : 0.36})`,
        providerGlow: `rgba(${accentRgb}, ${isLight ? 0.16 : 0.14})`,
        errorLine: `rgba(${dangerRgb}, ${isLight ? 0.75 : 0.65})`,
        errorLineStrong: `rgba(${dangerRgb}, ${isLight ? 0.95 : 0.9})`,
        errorGlow: `rgba(${dangerRgb}, ${isLight ? 0.2 : 0.22})`,
        packetBase: isLight ? 0.5 : 0.55,
      };
    }

    function computeTraceStats(pts) {
      let totalLen = 0;
      const segs = [];
      for (let j = 0; j < pts.length - 1; j++) {
        const a = pts[j];
        const b = pts[j + 1];
        const len = Math.hypot(b.x - a.x, b.y - a.y);
        if (len > 0) {
          segs.push({ ax: a.x, ay: a.y, bx: b.x, by: b.y, len, start: totalLen });
          totalLen += len;
        }
      }
      return { segs, totalLen };
    }

    function buildProviderTraces() {
      const nodes = document.querySelectorAll(".login-provider-node");
      if (!form || !nodes.length) return;
      const card = form.getBoundingClientRect();
      if (card.width === 0 || card.height === 0) return;

      const isMobile = window.matchMedia && window.matchMedia("(max-width: 720px)").matches;
      nodes.forEach((node, idx) => {
        const r = node.getBoundingClientRect();
        if (r.width === 0 || r.height === 0) return;

        let sx = r.left + r.width / 2;
        let sy = r.top + r.height / 2;
        let tx = card.left + card.width / 2;
        let ty = card.top + card.height / 2;
        let pts = [];

        if (isMobile) {
          // Mobile: 2 node di atas card dan 2 node di bawah card.
          const corner = node.getAttribute("data-corner") || "";
          const isTop = corner.includes("t");
          const isLeft = corner.includes("l");
          sx = r.left + r.width / 2;
          sy = isTop ? r.bottom : r.top;
          tx = card.left + card.width * (isLeft ? 0.32 : 0.68);
          ty = isTop ? card.top : card.bottom;
          const midY = sy + (ty - sy) * 0.5;
          pts = [
            { x: sx, y: sy },
            { x: sx, y: midY },
            { x: tx, y: midY },
            { x: tx, y: ty },
          ];
        } else {
          // Desktop: 4 corner nodes route cleanly with a 45-degree PCB bend into the card sides.
          const corner = node.getAttribute("data-corner") || "";
          const isLeft = corner.includes("l");
          const isTop = corner.includes("t");
          sx = isLeft ? r.right : r.left;
          sy = r.top + r.height / 2;
          tx = isLeft ? card.left : card.right;
          ty = card.top + card.height * (isTop ? 0.34 : 0.66);

          const dx = tx - sx;
          const dy = ty - sy;
          const absY = Math.abs(dy);
          const absX = Math.abs(dx);
          const diag = Math.min(absY, absX * 0.55);
          const dirX = dx >= 0 ? 1 : -1;
          const dirY = dy >= 0 ? 1 : -1;
          const lead = (absX - diag) * 0.45;
          const x1 = sx + dirX * lead;
          const x2 = x1 + dirX * diag;
          const y2 = sy + dirY * diag;

          pts = [
            { x: sx, y: sy },
            { x: x1, y: sy },
            { x: x2, y: y2 },
          ];
          if (Math.abs(y2 - ty) > 1) pts.push({ x: x2, y: ty });
          pts.push({ x: tx, y: ty });
        }

        const { segs, totalLen } = computeTraceStats(pts);
        if (totalLen < 8) return;
        const traceIdx = traces.length;
        traces.push({ pts, segs, totalLen, provider: true });

        // Continuous glowing data packets flowing from provider node -> center card.
        const count = isMobile ? 1 : 2;
        for (let k = 0; k < count; k++) {
          packets.push({
            traceIdx,
            dist: (totalLen / count) * k,
            speed: 74,
            tail: isMobile ? 18 : 34,
            provider: true,
          });
        }
      });
    }

    function buildTraces() {
      traces = [];
      packets = [];
      const step = 40;
      const cols = Math.max(8, Math.floor(width / step));
      const rows = Math.max(6, Math.floor(height / step));
      const cx = width / 2;
      const cy = height / 2;
      const cardRect = form ? form.getBoundingClientRect() : null;
      const minDist = cardRect ? Math.max(cardRect.width, cardRect.height) * 0.44 : 130;
      const traceCount = Math.min(32, Math.max(14, Math.floor((width * height) / 40000)));

      for (let i = 0; i < traceCount; i++) {
        const edge = i % 4;
        let sx = 0;
        let sy = 0;
        if (edge === 0) {
          sx = Math.floor(Math.random() * cols) * step;
          sy = 0;
        } else if (edge === 1) {
          sx = Math.floor(Math.random() * cols) * step;
          sy = Math.ceil(height / step) * step;
        } else if (edge === 2) {
          sx = 0;
          sy = Math.floor(Math.random() * rows) * step;
        } else {
          sx = Math.ceil(width / step) * step;
          sy = Math.floor(Math.random() * rows) * step;
        }

        const angle = Math.atan2(cy - sy, cx - sx) + (Math.random() - 0.5) * 0.42;
        const targetDist = minDist + Math.random() * 56;
        const tx = Math.round((cx - Math.cos(angle) * targetDist) / step) * step;
        const ty = Math.round((cy - Math.sin(angle) * targetDist) / step) * step;

        const pts = [{ x: sx, y: sy }];
        const dx = tx - sx;
        const dy = ty - sy;
        const horizFirst = (i + edge) % 2 === 0;

        if (horizFirst) {
          const midX = sx + Math.round((dx * (0.4 + Math.random() * 0.25)) / step) * step;
          pts.push({ x: midX, y: sy });
          const diag = Math.min(Math.abs(tx - midX), Math.abs(dy));
          const diagStep = Math.round((diag * 0.5) / step) * step;
          if (diagStep >= step) {
            const sdx = tx >= midX ? diagStep : -diagStep;
            const sdy = dy >= 0 ? diagStep : -diagStep;
            pts.push({ x: midX + sdx, y: sy + sdy });
            pts.push({ x: midX + sdx, y: ty });
          } else {
            pts.push({ x: midX, y: ty });
          }
          pts.push({ x: tx, y: ty });
        } else {
          const midY = sy + Math.round((dy * (0.4 + Math.random() * 0.25)) / step) * step;
          pts.push({ x: sx, y: midY });
          const diag = Math.min(Math.abs(dx), Math.abs(ty - midY));
          const diagStep = Math.round((diag * 0.5) / step) * step;
          if (diagStep >= step) {
            const sdx = dx >= 0 ? diagStep : -diagStep;
            const sdy = ty >= midY ? diagStep : -diagStep;
            pts.push({ x: sx + sdx, y: midY + sdy });
            pts.push({ x: tx, y: midY + sdy });
          } else {
            pts.push({ x: tx, y: midY });
          }
          pts.push({ x: tx, y: ty });
        }

        let totalLen = 0;
        const segs = [];
        for (let j = 0; j < pts.length - 1; j++) {
          const a = pts[j];
          const b = pts[j + 1];
          const len = Math.hypot(b.x - a.x, b.y - a.y);
          if (len > 0) {
            segs.push({ ax: a.x, ay: a.y, bx: b.x, by: b.y, len, start: totalLen });
            totalLen += len;
          }
        }
        if (totalLen < 60) continue;

        const traceIdx = traces.length;
        traces.push({ pts, segs, totalLen });

        const pCount = Math.random() > 0.5 ? 2 : 1;
        for (let k = 0; k < pCount; k++) {
          packets.push({
            traceIdx,
            dist: Math.random() * totalLen,
            speed: 56 + Math.random() * 68,
            tail: 26 + Math.random() * 34,
          });
        }
      }

      buildProviderTraces();
    }

    function pointOnTrace(trace, d) {
      const clamped = Math.max(0, Math.min(trace.totalLen, d));
      for (let i = 0; i < trace.segs.length; i++) {
        const s = trace.segs[i];
        if (clamped <= s.start + s.len || i === trace.segs.length - 1) {
          const t = s.len > 0 ? (clamped - s.start) / s.len : 0;
          return { x: s.ax + (s.bx - s.ax) * t, y: s.ay + (s.by - s.ay) * t };
        }
      }
      return { x: 0, y: 0 };
    }

    function render(dt) {
      ctx.clearRect(0, 0, width, height);

      const isError = visualState === "error";
      const isSuccess = visualState === "success";
      const activeRgb = isError ? palette.dangerRgb : palette.accentRgb;
      const activeColor = isError ? palette.danger : palette.accent;

      // Base PCB traces & junction nodes
      for (let i = 0; i < traces.length; i++) {
        const tr = traces[i];
        const isProv = !!tr.provider;
        const provError = isProv && isError;
        if (isProv) {
          ctx.lineWidth = 4.5;
          ctx.strokeStyle = provError ? palette.errorGlow : palette.providerGlow;
          ctx.beginPath();
          ctx.moveTo(tr.pts[0].x, tr.pts[0].y);
          for (let j = 1; j < tr.pts.length; j++) ctx.lineTo(tr.pts[j].x, tr.pts[j].y);
          ctx.stroke();
        }
        ctx.lineWidth = isProv ? (provError ? 2 : 1.5) : 1;
        ctx.strokeStyle = isProv
          ? provError
            ? palette.errorLineStrong
            : palette.providerLine
          : palette.line;
        ctx.beginPath();
        ctx.moveTo(tr.pts[0].x, tr.pts[0].y);
        for (let j = 1; j < tr.pts.length; j++) {
          ctx.lineTo(tr.pts[j].x, tr.pts[j].y);
        }
        ctx.stroke();

        ctx.fillStyle = isProv ? (provError ? palette.danger : palette.accent) : palette.node;
        for (let j = 1; j < tr.pts.length - 1; j++) {
          ctx.beginPath();
          ctx.arc(tr.pts[j].x, tr.pts[j].y, isProv ? 2.4 : 2, 0, Math.PI * 2);
          ctx.fill();
        }

        if (isProv) {
          const first = tr.pts[0];
          ctx.fillStyle = provError ? palette.danger : palette.accent;
          ctx.beginPath();
          ctx.arc(first.x, first.y, isSuccess ? 4.6 : 3.2, 0, Math.PI * 2);
          ctx.fill();
        }

        const last = tr.pts[tr.pts.length - 1];
        ctx.strokeStyle = isProv ? (provError ? palette.danger : palette.accent) : palette.lineStrong;
        ctx.beginPath();
        ctx.arc(last.x, last.y, isProv ? 3.8 : 3.2, 0, Math.PI * 2);
        ctx.stroke();
      }

      // Aliran data besar pada 4 jalur provider saat token valid.
      if (isSuccess && !reducedMotion) {
        const t = Math.min(1, successProgress);
        const eased = t < 0.5 ? 2 * t * t : 1 - Math.pow(-2 * t + 2, 2) / 2;
        ctx.lineCap = "round";
        ctx.lineJoin = "round";
        for (let i = 0; i < traces.length; i++) {
          const tr = traces[i];
          if (!tr.provider) continue;
          const headDist = tr.totalLen * eased;
          const steps = 24;

          const drawSurge = (strokeStyle, lineWidth) => {
            ctx.strokeStyle = strokeStyle;
            ctx.lineWidth = lineWidth;
            ctx.beginPath();
            for (let s = 0; s <= steps; s++) {
              const pt = pointOnTrace(tr, (headDist * s) / steps);
              if (s === 0) ctx.moveTo(pt.x, pt.y);
              else ctx.lineTo(pt.x, pt.y);
            }
            ctx.stroke();
          };

          drawSurge(`rgba(${palette.accentRgb}, 0.22)`, 14);
          drawSurge(`rgba(${palette.accentRgb}, 0.55)`, 7);
          drawSurge(palette.accent, 3.2);

          const hp = pointOnTrace(tr, headDist);
          ctx.fillStyle = `rgba(${palette.accentRgb}, 0.35)`;
          ctx.beginPath();
          ctx.arc(hp.x, hp.y, 11, 0, Math.PI * 2);
          ctx.fill();

          ctx.fillStyle = "#ffffff";
          ctx.beginPath();
          ctx.arc(hp.x, hp.y, 4.2, 0, Math.PI * 2);
          ctx.fill();
        }
        ctx.lineCap = "butt";
        ctx.lineJoin = "miter";
      }

      // Highlight traces near cursor
      if (mouse.active && !reducedMotion) {
        ctx.lineWidth = 1;
        for (let i = 0; i < traces.length; i++) {
          const tr = traces[i];
          let near = false;
          for (let j = 0; j < tr.segs.length; j++) {
            const s = tr.segs[j];
            const mx = (s.ax + s.bx) * 0.5;
            const my = (s.ay + s.by) * 0.5;
            if (Math.hypot(mx - mouse.x, my - mouse.y) < 120) {
              near = true;
              break;
            }
          }
          if (near) {
            ctx.strokeStyle = palette.hoverLine;
            ctx.beginPath();
            ctx.moveTo(tr.pts[0].x, tr.pts[0].y);
            for (let j = 1; j < tr.pts.length; j++) {
              ctx.lineTo(tr.pts[j].x, tr.pts[j].y);
            }
            ctx.stroke();
          }
        }
      }

      if (reducedMotion) return;

      // Moving data packets
      const speedBoost = 1 + burst * 4;
      const packetAlpha = Math.min(0.95, palette.packetBase + burst * 0.4);
      for (let i = 0; i < packets.length; i++) {
        const p = packets[i];
        const tr = traces[p.traceIdx];
        if (!tr) continue;
        p.dist += p.speed * dt * speedBoost;
        if (p.dist > tr.totalLen + p.tail) {
          p.dist = -p.tail;
        }
        const head = Math.min(tr.totalLen, p.dist);
        const tail = Math.max(0, p.dist - p.tail);
        if (head <= tail) continue;

        const pRgb = p.provider ? activeRgb : palette.accentRgb;
        const pColor = p.provider ? activeColor : palette.accent;
        ctx.strokeStyle = `rgba(${pRgb}, ${p.provider ? Math.min(1, packetAlpha + 0.25) : packetAlpha})`;
        ctx.lineWidth = p.provider ? 2.2 : 1.6;
        ctx.beginPath();
        const steps = 8;
        for (let s = 0; s <= steps; s++) {
          const pt = pointOnTrace(tr, tail + ((head - tail) * s) / steps);
          if (s === 0) ctx.moveTo(pt.x, pt.y);
          else ctx.lineTo(pt.x, pt.y);
        }
        ctx.stroke();

        const hp = pointOnTrace(tr, head);
        ctx.fillStyle = pColor;
        const sq = p.provider ? 4.4 : 3.6;
        ctx.fillRect(hp.x - sq / 2, hp.y - sq / 2, sq, sq);
      }

      // Click ripples
      for (let i = ripples.length - 1; i >= 0; i--) {
        const r = ripples[i];
        r.r += 240 * dt;
        r.life -= dt * 0.95;
        if (r.life <= 0) {
          ripples.splice(i, 1);
          continue;
        }
        ctx.strokeStyle = `rgba(${palette.accentRgb}, ${(r.life * 0.42).toFixed(3)})`;
        ctx.lineWidth = 1;
        ctx.beginPath();
        ctx.arc(r.x, r.y, r.r, 0, Math.PI * 2);
        ctx.stroke();
      }
    }

    function loop(ts) {
      if (document.hidden) {
        rafId = 0;
        lastTs = 0;
        return;
      }
      if (!lastTs) lastTs = ts;
      const dt = Math.min(0.05, (ts - lastTs) / 1000);
      lastTs = ts;
      burst = Math.max(0, burst - dt * 1.15);
      if (visualState === "success" && successProgress < 1) {
        successProgress = Math.min(1, successProgress + dt / SUCCESS_DURATION);
        if (successProgress >= 1 && typeof successDoneCb === "function") {
          const cb = successDoneCb;
          successDoneCb = null;
          setTimeout(cb, 120);
        }
      }
      render(dt);
      rafId = requestAnimationFrame(loop);
    }

    function startLoop() {
      if (reducedMotion || document.hidden || rafId) return;
      lastTs = 0;
      rafId = requestAnimationFrame(loop);
    }

    function resize() {
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      width = window.innerWidth;
      height = window.innerHeight;
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = width + "px";
      canvas.style.height = height + "px";
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      palette = readPalette();
      buildTraces();
      render(0);
    }

    triggerBurst = () => {
      if (reducedMotion) return;
      burst = 1;
      if (form) {
        const r = form.getBoundingClientRect();
        ripples.push({ x: r.left + r.width / 2, y: r.top + r.height / 2, r: 10, life: 1 });
      }
      startLoop();
    };

    setLoginVisualState = (state) => {
      visualState = state || "idle";
      if (reducedMotion) render(0);
      else startLoop();
    };

    playSuccessFlow = (cb) => {
      if (reducedMotion || document.hidden || !isLoginFlashbangEnabled()) {
        cb();
        return;
      }
      visualState = "success";
      successProgress = 0;
      burst = 0.6;
      successDoneCb = () => {
        if (flashbangEl && isLoginFlashbangEnabled()) {
          document.body.classList.add("is-logging-in");
          flashbangEl.classList.remove("is-active");
          void flashbangEl.offsetWidth;
          flashbangEl.classList.add("is-active");
          setTimeout(cb, FLASHBANG_DURATION_MS);
          return;
        }
        cb();
      };
      startLoop();
    };

    window.addEventListener("resize", resize);
    window.addEventListener("pointermove", (e) => {
      mouse.x = e.clientX;
      mouse.y = e.clientY;
      mouse.active = true;
    });
    let syncRaf = 0;
    let settleTimer = 0;
    function scheduleTraceSync() {
      if (syncRaf) return;
      syncRaf = requestAnimationFrame(() => {
        syncRaf = 0;
        buildTraces();
        render(0);
      });
      if (settleTimer) clearTimeout(settleTimer);
      settleTimer = setTimeout(() => {
        settleTimer = 0;
        buildTraces();
        render(0);
      }, 260);
    }
    window.addEventListener("scroll", scheduleTraceSync, { passive: true });
    if (window.visualViewport) {
      window.visualViewport.addEventListener("resize", scheduleTraceSync, { passive: true });
      window.visualViewport.addEventListener("scroll", scheduleTraceSync, { passive: true });
    }
    window.addEventListener("pointerleave", () => {
      mouse.active = false;
    });
    window.addEventListener("pointerdown", (e) => {
      if (reducedMotion) return;
      if (form && form.contains(e.target)) return;
      ripples.push({ x: e.clientX, y: e.clientY, r: 6, life: 1 });
    });
    document.addEventListener("visibilitychange", () => {
      if (!document.hidden) startLoop();
    });

    if (typeof MutationObserver !== "undefined") {
      new MutationObserver(() => {
        palette = readPalette();
        scheduleTraceSync();
        if (reducedMotion) render(0);
      }).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    }

    function randomizeProviderNodes() {
      const nodes = Array.from(document.querySelectorAll(".login-provider-node"));
      if (!nodes.length) return;
      const isMobile = window.matchMedia && window.matchMedia("(max-width: 720px)").matches;
      const corners = ["tl", "tr", "bl", "br"];
      // Fisher-Yates shuffle agar posisi tiap provider berganti setiap refresh.
      for (let i = corners.length - 1; i > 0; i--) {
        const j = Math.floor(Math.random() * (i + 1));
        [corners[i], corners[j]] = [corners[j], corners[i]];
      }
      const bounds = isMobile
        ? {
            tl: { x: [18, 36], y: [14, 21] },
            tr: { x: [64, 82], y: [14, 21] },
            bl: { x: [18, 36], y: [79, 86] },
            br: { x: [64, 82], y: [79, 86] },
          }
        : {
            tl: { x: [12, 26], y: [16, 36] },
            tr: { x: [74, 88], y: [16, 36] },
            bl: { x: [12, 26], y: [64, 84] },
            br: { x: [74, 88], y: [64, 84] },
          };
      const cardRect = form ? form.getBoundingClientRect() : null;
      const vw = window.innerWidth || 1;
      const vh = window.innerHeight || 1;
      nodes.forEach((node, idx) => {
        const corner = corners[idx % corners.length];
        node.setAttribute("data-corner", corner);
        const b = bounds[corner];
        let lx = b.x[0] + Math.random() * (b.x[1] - b.x[0]);
        let ty = b.y[0] + Math.random() * (b.y[1] - b.y[0]);
        if (cardRect && cardRect.width > 0 && cardRect.height > 0) {
          const pad = isMobile ? 64 : 84;
          const px = (lx / 100) * vw;
          const py = (ty / 100) * vh;
          const overlapsCard =
            px > cardRect.left - pad &&
            px < cardRect.right + pad &&
            py > cardRect.top - pad &&
            py < cardRect.bottom + pad;
          if (overlapsCard) {
            ty = corner.startsWith("t") ? 12 : 88;
          }
        }
        node.style.left = Math.min(90, Math.max(10, lx)).toFixed(1) + "%";
        node.style.top = Math.min(92, Math.max(8, ty)).toFixed(1) + "%";
      });
    }

    randomizeProviderNodes();
    resize();
    startLoop();
    let lastMobile = window.matchMedia && window.matchMedia("(max-width: 720px)").matches;
    window.addEventListener("resize", () => {
      const nowMobile = window.matchMedia && window.matchMedia("(max-width: 720px)").matches;
      if (nowMobile !== lastMobile) {
        lastMobile = nowMobile;
        randomizeProviderNodes();
        scheduleTraceSync();
      }
    }, { passive: true });
  }
})();
