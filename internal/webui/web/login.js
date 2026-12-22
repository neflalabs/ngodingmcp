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

  if (new URLSearchParams(location.search).get("error") === "1") {
    const error = document.getElementById("error");
    if (error) error.classList.add("visible");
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

  // Form POST melakukan navigasi; tandai tombol agar tidak bisa diklik dua kali
  // selagi request berjalan.
  const form = document.getElementById("loginForm");
  const submit = document.getElementById("btnSignIn");
  let triggerBurst = () => {};

  if (form && submit) {
    form.addEventListener("submit", () => {
      submit.disabled = true;
      submit.classList.add("busy");
      submit.textContent = "Signing in…";
      triggerBurst();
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
      const accentRgb = hexToRgb(accentHex, isLight ? "47, 111, 102" : "94, 234, 212");
      const borderRgb = hexToRgb(borderHex, isLight ? "220, 213, 202" : "42, 49, 60");
      return {
        accent: accentHex,
        accentRgb,
        line: `rgba(${borderRgb}, ${isLight ? 0.85 : 0.72})`,
        lineStrong: `rgba(${borderRgb}, ${isLight ? 1 : 0.95})`,
        node: `rgba(${borderRgb}, ${isLight ? 0.95 : 0.9})`,
        hoverLine: `rgba(${accentRgb}, ${isLight ? 0.24 : 0.22})`,
        packetBase: isLight ? 0.5 : 0.55,
      };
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

      // Base PCB traces & junction nodes
      ctx.lineWidth = 1;
      for (let i = 0; i < traces.length; i++) {
        const tr = traces[i];
        ctx.strokeStyle = palette.line;
        ctx.beginPath();
        ctx.moveTo(tr.pts[0].x, tr.pts[0].y);
        for (let j = 1; j < tr.pts.length; j++) {
          ctx.lineTo(tr.pts[j].x, tr.pts[j].y);
        }
        ctx.stroke();

        ctx.fillStyle = palette.node;
        for (let j = 1; j < tr.pts.length - 1; j++) {
          ctx.beginPath();
          ctx.arc(tr.pts[j].x, tr.pts[j].y, 2, 0, Math.PI * 2);
          ctx.fill();
        }

        const last = tr.pts[tr.pts.length - 1];
        ctx.strokeStyle = palette.lineStrong;
        ctx.beginPath();
        ctx.arc(last.x, last.y, 3.2, 0, Math.PI * 2);
        ctx.stroke();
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

        ctx.strokeStyle = `rgba(${palette.accentRgb}, ${packetAlpha})`;
        ctx.lineWidth = 1.6;
        ctx.beginPath();
        const steps = 8;
        for (let s = 0; s <= steps; s++) {
          const pt = pointOnTrace(tr, tail + ((head - tail) * s) / steps);
          if (s === 0) ctx.moveTo(pt.x, pt.y);
          else ctx.lineTo(pt.x, pt.y);
        }
        ctx.stroke();

        const hp = pointOnTrace(tr, head);
        ctx.fillStyle = palette.accent;
        ctx.fillRect(hp.x - 1.8, hp.y - 1.8, 3.6, 3.6);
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

    window.addEventListener("resize", resize);
    window.addEventListener("pointermove", (e) => {
      mouse.x = e.clientX;
      mouse.y = e.clientY;
      mouse.active = true;
    });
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
        if (reducedMotion) render(0);
      }).observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme"] });
    }

    resize();
    startLoop();
  }
})();
