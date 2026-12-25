// mermaid.js — Zero-dependency, XSS-safe SVG renderer for common dev Mermaid diagrams:
// flowchart/graph, sequenceDiagram, stateDiagram(-v2), erDiagram, classDiagram, gitGraph, pie,
// xychart-beta, gantt, timeline, mindmap, quadrantChart, treeView(-beta).
// Matches NgodingMCP dark/light CSS variables with graceful fallback to code blocks.

import { escapeHtml } from "./core.js";

const HEADER_RE = /^(?:flowchart|graph)\s+(LR|RL|TD|TB|BT)\s*$/i;
const SEQ_HEADER_RE = /^sequenceDiagram\s*$/i;
const SEQ_PART_RE = /^(participant|actor)\s+([A-Za-z0-9_.-]+)(?:\s+as\s+(.+))?$/i;
const SEQ_NOTE_RE = /^Note\s+(left of|right of|over)\s+([A-Za-z0-9_.-]+)(?:\s*,\s*([A-Za-z0-9_.-]+))?\s*:\s*(.*)$/i;
const SEQ_MSG_RE = /^([A-Za-z0-9_.-]+)\s*(-->>|->>|-->|->|--x|-x|--\)|-\))[+-]?\s*([A-Za-z0-9_.-]+)\s*:\s*(.*)$/;
const SEQ_SKIP_RE = /^(?:autonumber|title|activate|deactivate|loop|alt|else|opt|par|and|critical|break|rect|end|create|destroy|link|links|properties|details|box)\b/i;
const EDGE_RE = /(-->|==>|-\.->|---|\.\.\.|===)(?:\|([^|]*)\|)?/;
const NODE_DEF_RE = /^([A-Za-z0-9_.-]+)\s*(\(\[|\[\(|\(\(|\[|\(|\{)?([\s\S]*)$/;

function stripQuotes(s) {
  const t = s.trim();
  if ((t.startsWith('"') && t.endsWith('"')) || (t.startsWith("'") && t.endsWith("'"))) {
    return t.slice(1, -1);
  }
  return t;
}

function parseNodeToken(raw) {
  const s = raw.trim();
  if (!s) return null;

  const m = s.match(NODE_DEF_RE);
  if (!m) return null;
  const id = m[1];
  const opener = m[2] || "";
  const rest = m[3] || "";

  if (!opener) {
    if (rest.trim()) return null;
    return { id, label: null, shape: null };
  }

  let closer = "";
  let shape = "rect";
  if (opener === "([") { closer = "])"; shape = "stadium"; }
  else if (opener === "[(") { closer = ")]"; shape = "cylinder"; }
  else if (opener === "((") { closer = "))"; shape = "circle"; }
  else if (opener === "[") { closer = "]"; shape = "rect"; }
  else if (opener === "(") { closer = ")"; shape = "rounded"; }
  else if (opener === "{") { closer = "}"; shape = "diamond"; }

  const rTrim = rest.trim();
  if (!rTrim.endsWith(closer)) return null;
  const inner = rTrim.slice(0, rTrim.length - closer.length);
  return { id, label: stripQuotes(inner), shape };
}

function parseFlowchart(source) {
  const rawLines = String(source || "").replace(/\r\n/g, "\n").split("\n");
  const lines = [];
  for (const rl of rawLines) {
    const trimmed = rl.trim();
    if (!trimmed || trimmed.startsWith("%%")) continue;
    lines.push(trimmed);
  }
  if (!lines.length) return null;

  const header = lines[0].match(HEADER_RE);
  if (!header) return null;

  const dirRaw = header[1].toUpperCase();
  const dir = dirRaw === "TB" ? "TD" : dirRaw;
  const nodes = new Map();
  const edges = [];
  let order = 0;

  function ensureNode(parsed) {
    if (!parsed) return null;
    let node = nodes.get(parsed.id);
    if (!node) {
      node = {
        id: parsed.id,
        label: parsed.label !== null ? parsed.label : parsed.id,
        shape: parsed.shape || "rect",
        order: order++,
      };
      nodes.set(parsed.id, node);
    } else {
      if (parsed.label !== null) node.label = parsed.label;
      if (parsed.shape) node.shape = parsed.shape;
    }
    return node;
  }

  for (let i = 1; i < lines.length; i++) {
    let stmt = lines[i].replace(/;\s*$/, "").trim();
    if (!stmt || /^(?:classDef|class|style|linkStyle|subgraph|end|click)\b/i.test(stmt)) {
      continue;
    }

    // Handle chained statements: A -->|lbl| B --> C
    const parts = [];
    const operators = [];
    let cursor = stmt;

    while (cursor.length > 0) {
      // Support `-- text -->` inline edge label syntax
      const inlineLabel = cursor.match(/--\s+([^-]+?)\s+(-->|---)/);
      const plainEdge = cursor.match(EDGE_RE);

      let chosen = null;
      let label = "";
      let style = "solid";
      let arrow = true;

      if (inlineLabel && (!plainEdge || inlineLabel.index < plainEdge.index)) {
        chosen = inlineLabel;
        label = inlineLabel[1].trim();
        arrow = inlineLabel[2] === "-->";
        style = "solid";
      } else if (plainEdge) {
        chosen = plainEdge;
        const op = plainEdge[1];
        label = (plainEdge[2] || "").trim();
        if (op === "-.->" || op === "...") style = "dashed";
        else if (op === "==>" || op === "===") style = "thick";
        arrow = op === "-->" || op === "-.->" || op === "==>";
      }

      if (!chosen) {
        parts.push(cursor.trim());
        break;
      }

      parts.push(cursor.slice(0, chosen.index).trim());
      operators.push({ label, style, arrow });
      cursor = cursor.slice(chosen.index + chosen[0].length).trim();
    }

    if (parts.length === 1) {
      ensureNode(parseNodeToken(parts[0]));
      continue;
    }

    let prev = ensureNode(parseNodeToken(parts[0]));
    for (let j = 0; j < operators.length; j++) {
      const next = ensureNode(parseNodeToken(parts[j + 1]));
      if (prev && next) {
        edges.push({
          from: prev.id,
          to: next.id,
          label: operators[j].label,
          style: operators[j].style,
          arrow: operators[j].arrow,
        });
      }
      prev = next;
    }
  }

  if (nodes.size === 0) return null;
  return { dir, nodes: Array.from(nodes.values()), edges };
}

function measureNode(node, isHoriz) {
  const textLen = Math.max(2, node.label.length);
  const textW = textLen * 7.8;
  if (node.shape === "diamond") {
    const w = Math.max(88, textW + 40);
    const h = Math.max(54, Math.min(82, w * 0.56));
    return { w, h };
  }
  if (node.shape === "circle") {
    const d = Math.max(58, textW + 24);
    return { w: d, h: d };
  }
  if (node.shape === "cylinder") {
    return { w: Math.max(96, textW + 32), h: 52 };
  }
  return { w: Math.max(isHoriz ? 92 : 104, textW + 28), h: 40 };
}

function layoutGraph(graph) {
  const isHoriz = graph.dir === "LR" || graph.dir === "RL";
  const reverse = graph.dir === "RL" || graph.dir === "BT";

  const nodeMap = new Map();
  const indeg = new Map();
  const adj = new Map();
  const rank = new Map();

  for (const n of graph.nodes) {
    const dim = measureNode(n, isHoriz);
    n.w = dim.w;
    n.h = dim.h;
    nodeMap.set(n.id, n);
    indeg.set(n.id, 0);
    adj.set(n.id, []);
    rank.set(n.id, 0);
  }

  for (const e of graph.edges) {
    if (e.from === e.to) continue;
    adj.get(e.from).push(e.to);
    indeg.set(e.to, indeg.get(e.to) + 1);
  }

  // Topological longest-path rank assignment (with cycle safety)
  const queue = [];
  for (const n of graph.nodes) {
    if (indeg.get(n.id) === 0) queue.push(n.id);
  }
  const visited = new Set();
  while (queue.length) {
    const u = queue.shift();
    visited.add(u);
    for (const v of adj.get(u)) {
      rank.set(v, Math.max(rank.get(v), rank.get(u) + 1));
      indeg.set(v, indeg.get(v) - 1);
      if (indeg.get(v) === 0) queue.push(v);
    }
  }
  for (const n of graph.nodes) {
    if (!visited.has(n.id)) rank.set(n.id, 0);
  }

  let maxRank = 0;
  for (const r of rank.values()) maxRank = Math.max(maxRank, r);

  const layers = Array.from({ length: maxRank + 1 }, () => []);
  for (const n of graph.nodes) {
    const r = reverse ? maxRank - rank.get(n.id) : rank.get(n.id);
    n.rank = r;
    layers[r].push(n);
  }
  for (const layer of layers) {
    layer.sort((a, b) => a.order - b.order);
  }

  const pad = 28;
  const maxLabelW = graph.edges.reduce((m, e) => Math.max(m, e.label ? e.label.length * 7 + 16 : 0), 0);
  const rankGap = isHoriz ? Math.max(58, maxLabelW + 24) : 58;
  const crossGap = isHoriz ? 28 : 34;

  // Measure each layer
  const layerSpan = layers.map((layer) => {
    const main = layer.reduce((m, n) => Math.max(m, isHoriz ? n.w : n.h), 0);
    const cross =
      layer.reduce((sum, n) => sum + (isHoriz ? n.h : n.w), 0) +
      Math.max(0, layer.length - 1) * crossGap;
    return { main, cross };
  });

  const maxCross = layerSpan.reduce((m, s) => Math.max(m, s.cross), 0);
  let mainPos = pad;

  for (let r = 0; r < layers.length; r++) {
    const layer = layers[r];
    const span = layerSpan[r];
    let crossPos = pad + (maxCross - span.cross) / 2;

    for (const n of layer) {
      if (isHoriz) {
        n.x = mainPos + (span.main - n.w) / 2;
        n.y = crossPos;
        crossPos += n.h + crossGap;
      } else {
        n.x = crossPos;
        n.y = mainPos + (span.main - n.h) / 2;
        crossPos += n.w + crossGap;
      }
      n.cx = n.x + n.w / 2;
      n.cy = n.y + n.h / 2;
    }
    mainPos += span.main + rankGap;
  }

  const width = Math.ceil(isHoriz ? mainPos - rankGap + pad : maxCross + pad * 2);
  const height = Math.ceil(isHoriz ? maxCross + pad * 2 : mainPos - rankGap + pad);
  return { width, height, nodeMap, isHoriz };
}

function renderNodeSvg(n) {
  const label = escapeHtml(n.label);
  const textEl = `<text x="${n.cx}" y="${n.cy}" text-anchor="middle" dominant-baseline="central" class="mm-label">${label}</text>`;

  if (n.shape === "cylinder") {
    const ry = 7;
    const x = n.x;
    const y = n.y;
    const w = n.w;
    const h = n.h;
    const path = [
      `M ${x} ${y + ry}`,
      `A ${w / 2} ${ry} 0 0 1 ${x + w} ${y + ry}`,
      `L ${x + w} ${y + h - ry}`,
      `A ${w / 2} ${ry} 0 0 1 ${x} ${y + h - ry}`,
      `Z`,
    ].join(" ");
    const topArc = `M ${x} ${y + ry} A ${w / 2} ${ry} 0 0 0 ${x + w} ${y + ry}`;
    return `<g class="mm-node"><path d="${path}" class="mm-shape"/><path d="${topArc}" class="mm-shape-detail"/><text x="${n.cx}" y="${n.cy + 3}" text-anchor="middle" dominant-baseline="central" class="mm-label">${label}</text></g>`;
  }

  if (n.shape === "diamond") {
    const pts = `${n.cx},${n.y} ${n.x + n.w},${n.cy} ${n.cx},${n.y + n.h} ${n.x},${n.cy}`;
    return `<g class="mm-node"><polygon points="${pts}" class="mm-shape"/>${textEl}</g>`;
  }

  if (n.shape === "circle") {
    return `<g class="mm-node"><circle cx="${n.cx}" cy="${n.cy}" r="${n.w / 2}" class="mm-shape"/>${textEl}</g>`;
  }

  const rx = n.shape === "stadium" ? n.h / 2 : n.shape === "rounded" ? 12 : 6;
  return `<g class="mm-node"><rect x="${n.x}" y="${n.y}" width="${n.w}" height="${n.h}" rx="${rx}" class="mm-shape"/>${textEl}</g>`;
}

function renderEdgeSvg(e, nodeMap, isHoriz, markerId) {
  const from = nodeMap.get(e.from);
  const to = nodeMap.get(e.to);
  if (!from || !to) return "";

  let x1, y1, x2, y2, mx, my, d;
  if (isHoriz) {
    const forward = to.cx >= from.cx;
    x1 = forward ? from.x + from.w : from.x;
    y1 = from.cy;
    x2 = forward ? to.x : to.x + to.w;
    y2 = to.cy;
    const dx = Math.max(24, Math.abs(x2 - x1) * 0.45);
    const c1x = forward ? x1 + dx : x1 - dx;
    const c2x = forward ? x2 - dx : x2 + dx;
    d = `M ${x1} ${y1} C ${c1x} ${y1}, ${c2x} ${y2}, ${x2} ${y2}`;
    mx = (x1 + x2) / 2;
    my = (y1 + y2) / 2;
  } else {
    const forward = to.cy >= from.cy;
    x1 = from.cx;
    y1 = forward ? from.y + from.h : from.y;
    x2 = to.cx;
    y2 = forward ? to.y : to.y + to.h;
    const dy = Math.max(24, Math.abs(y2 - y1) * 0.45);
    const c1y = forward ? y1 + dy : y1 - dy;
    const c2y = forward ? y2 - dy : y2 + dy;
    d = `M ${x1} ${y1} C ${x1} ${c1y}, ${x2} ${c2y}, ${x2} ${y2}`;
    mx = (x1 + x2) / 2;
    my = (y1 + y2) / 2;
  }

  const cls = e.style === "dashed" ? "mm-edge mm-dashed" : e.style === "thick" ? "mm-edge mm-thick" : "mm-edge";
  const marker = e.arrow ? ` marker-end="url(#${markerId})"` : "";
  let labelSvg = "";
  if (e.label) {
    const lw = Math.max(24, e.label.length * 6.8 + 12);
    const lh = 18;
    labelSvg = `<g class="mm-edge-label"><rect x="${mx - lw / 2}" y="${my - lh / 2}" width="${lw}" height="${lh}" rx="4" class="mm-edge-label-bg"/><text x="${mx}" y="${my}" text-anchor="middle" dominant-baseline="central" class="mm-edge-text">${escapeHtml(e.label)}</text></g>`;
  }
  return `<path d="${d}" class="${cls}"${marker}/>${labelSvg}`;
}

function parseSequence(source) {
  const rawLines = String(source || "").replace(/\r\n/g, "\n").split("\n");
  const lines = [];
  for (const rl of rawLines) {
    const trimmed = rl.trim();
    if (!trimmed || trimmed.startsWith("%%")) continue;
    lines.push(trimmed);
  }
  if (!lines.length || !SEQ_HEADER_RE.test(lines[0])) return null;

  const participants = [];
  const pMap = new Map();
  const items = [];

  function ensureParticipant(id, kind = "participant", label = null) {
    let p = pMap.get(id);
    if (!p) {
      p = {
        id,
        kind,
        label: label !== null && label !== "" ? label : id,
        index: participants.length,
      };
      pMap.set(id, p);
      participants.push(p);
    } else {
      if (kind === "actor") p.kind = "actor";
      if (label !== null && label !== "") p.label = label;
    }
    return p;
  }

  for (let i = 1; i < lines.length; i++) {
    const stmt = lines[i].replace(/;\s*$/, "").trim();
    if (!stmt || SEQ_SKIP_RE.test(stmt)) continue;

    const pm = stmt.match(SEQ_PART_RE);
    if (pm) {
      ensureParticipant(pm[2], pm[1].toLowerCase(), pm[3] ? stripQuotes(pm[3]) : null);
      continue;
    }

    const nm = stmt.match(SEQ_NOTE_RE);
    if (nm) {
      const pos = nm[1].toLowerCase();
      const p1 = ensureParticipant(nm[2]);
      const p2 = nm[3] ? ensureParticipant(nm[3]) : null;
      items.push({ type: "note", pos, from: p1.id, to: p2 ? p2.id : p1.id, text: nm[4].trim() });
      continue;
    }

    const mm = stmt.match(SEQ_MSG_RE);
    if (mm) {
      const from = ensureParticipant(mm[1]);
      const arrowOp = mm[2];
      const to = ensureParticipant(mm[3]);
      const text = mm[4].trim();
      const dashed = arrowOp.startsWith("--");
      const open = arrowOp.endsWith(")") || arrowOp.endsWith(">") && !arrowOp.endsWith(">>");
      const cross = arrowOp.endsWith("x");
      items.push({ type: "msg", from: from.id, to: to.id, text, dashed, open, cross });
    }
  }

  if (participants.length === 0 || items.length === 0) return null;
  return { participants, pMap, items };
}

function renderSeqHeaderBox(p, cx, topY, boxW, boxH) {
  const label = escapeHtml(p.label);
  const x = cx - boxW / 2;
  if (p.kind === "actor") {
    const headY = topY + 10;
    const bodyTop = topY + 16;
    const bodyBot = topY + 26;
    return [
      `<g class="mm-seq-actor">`,
      `<circle cx="${cx}" cy="${headY}" r="6" class="mm-shape"/>`,
      `<line x1="${cx}" y1="${bodyTop}" x2="${cx}" y2="${bodyBot}" class="mm-edge"/>`,
      `<line x1="${cx - 10}" y1="${bodyTop + 4}" x2="${cx + 10}" y2="${bodyTop + 4}" class="mm-edge"/>`,
      `<line x1="${cx}" y1="${bodyBot}" x2="${cx - 8}" y2="${topY + 34}" class="mm-edge"/>`,
      `<line x1="${cx}" y1="${bodyBot}" x2="${cx + 8}" y2="${topY + 34}" class="mm-edge"/>`,
      `<text x="${cx}" y="${topY + boxH - 4}" text-anchor="middle" dominant-baseline="central" class="mm-label">${label}</text>`,
      `</g>`,
    ].join("");
  }
  return [
    `<g class="mm-node">`,
    `<rect x="${x}" y="${topY}" width="${boxW}" height="${boxH}" rx="6" class="mm-shape"/>`,
    `<text x="${cx}" y="${topY + boxH / 2}" text-anchor="middle" dominant-baseline="central" class="mm-label">${label}</text>`,
    `</g>`,
  ].join("");
}

function renderSequence(seq) {
  const { participants, pMap, items } = seq;
  const padX = 32;
  const padY = 24;
  const hasActor = participants.some((p) => p.kind === "actor");
  const headH = hasActor ? 52 : 38;
  const minColGap = 136;

  const boxWidths = participants.map((p) => Math.max(96, p.label.length * 7.6 + 24));
  const xs = new Array(participants.length).fill(0);
  xs[0] = padX + boxWidths[0] / 2;

  for (let i = 1; i < participants.length; i++) {
    const minDist = Math.max(minColGap, (boxWidths[i - 1] + boxWidths[i]) / 2 + 28);
    xs[i] = xs[i - 1] + minDist;
  }

  // Widen gaps slightly when adjacent message labels exceed column spacing
  for (const item of items) {
    if (item.type !== "msg" || !item.text) continue;
    const i1 = pMap.get(item.from).index;
    const i2 = pMap.get(item.to).index;
    if (i1 === i2) continue;
    const lo = Math.min(i1, i2);
    const hi = Math.max(i1, i2);
    const needed = item.text.length * 6.4 + 34;
    const span = xs[hi] - xs[lo];
    if (needed > span) {
      const extra = (needed - span) / (hi - lo);
      for (let k = lo + 1; k < xs.length; k++) {
        xs[k] += extra * Math.min(k - lo, hi - lo);
      }
    }
  }

  const last = participants.length - 1;
  let rightEdge = xs[last] + boxWidths[last] / 2;
  for (const item of items) {
    if (item.type === "msg" && item.from === item.to) {
      const x = xs[pMap.get(item.from).index];
      const lw = item.text ? Math.max(24, item.text.length * 6.4 + 10) : 0;
      rightEdge = Math.max(rightEdge, x + 38 + 6 + lw);
    }
  }
  const width = Math.ceil(rightEdge + padX);

  const rowGap = 38;
  const selfExtra = 18;
  const noteH = 26;
  let curY = padY + headH + 22;

  const rows = [];
  for (const item of items) {
    if (item.type === "note") {
      rows.push({ item, y: curY });
      curY += noteH + 16;
    } else if (item.from === item.to) {
      rows.push({ item, y: curY + 8 });
      curY += rowGap + selfExtra;
    } else {
      rows.push({ item, y: curY + 12 });
      curY += rowGap;
    }
  }

  const lifelineTop = padY + headH;
  const lifelineBot = curY + 12;
  const botBoxY = lifelineBot;
  const height = Math.ceil(botBoxY + headH + padY);

  const markerId = `mm-seq-arrow-${++diagramSeq}`;
  const crossId = `mm-seq-cross-${diagramSeq}`;

  const lifelinesSvg = participants
    .map((_, i) => `<line x1="${xs[i]}" y1="${lifelineTop}" x2="${xs[i]}" y2="${lifelineBot}" class="mm-seq-lifeline"/>`)
    .join("");

  const topBoxesSvg = participants
    .map((p, i) => renderSeqHeaderBox(p, xs[i], padY, boxWidths[i], headH))
    .join("");
  const botBoxesSvg = participants
    .map((p, i) => renderSeqHeaderBox(p, xs[i], botBoxY, boxWidths[i], headH))
    .join("");

  const bodySvg = rows.map(({ item, y }) => {
    if (item.type === "note") {
      const i1 = pMap.get(item.from).index;
      const i2 = pMap.get(item.to).index;
      const x1 = xs[Math.min(i1, i2)];
      const x2 = xs[Math.max(i1, i2)];
      const textW = Math.max(88, item.text.length * 6.8 + 24);
      let nx;
      let nw;
      if (item.pos === "left of") {
        nw = textW;
        nx = x1 - nw - 10;
      } else if (item.pos === "right of") {
        nw = textW;
        nx = x1 + 10;
      } else if (i1 === i2) {
        nw = textW;
        nx = x1 - nw / 2;
      } else {
        nw = Math.max(textW, x2 - x1 + 28);
        nx = (x1 + x2) / 2 - nw / 2;
      }
      nx = Math.max(8, nx);
      return `<g class="mm-seq-note"><rect x="${nx}" y="${y}" width="${nw}" height="${noteH}" rx="4" class="mm-seq-note-bg"/><text x="${nx + nw / 2}" y="${y + noteH / 2}" text-anchor="middle" dominant-baseline="central" class="mm-seq-note-text">${escapeHtml(item.text)}</text></g>`;
    }

    const i1 = pMap.get(item.from).index;
    const i2 = pMap.get(item.to).index;
    const cls = item.dashed ? "mm-edge mm-dashed" : "mm-edge";
    const marker = item.cross
      ? ` marker-end="url(#${crossId})"`
      : ` marker-end="url(#${markerId})"`;

    if (i1 === i2) {
      const x = xs[i1];
      const loopW = 38;
      const loopH = 22;
      const d = `M ${x} ${y} H ${x + loopW} V ${y + loopH} H ${x}`;
      let labelSvg = "";
      if (item.text) {
        const lw = Math.max(24, item.text.length * 6.4 + 10);
        const lx = x + loopW + 6;
        labelSvg = `<rect x="${lx}" y="${y + loopH / 2 - 9}" width="${lw}" height="18" rx="4" class="mm-edge-label-bg"/><text x="${lx + 5}" y="${y + loopH / 2}" text-anchor="start" dominant-baseline="central" class="mm-edge-text">${escapeHtml(item.text)}</text>`;
      }
      return `<path d="${d}" class="${cls}"${marker}/>${labelSvg}`;
    }

    const x1 = xs[i1];
    const x2 = xs[i2];
    const mx = (x1 + x2) / 2;
    let labelSvg = "";
    if (item.text) {
      const lw = Math.max(24, item.text.length * 6.4 + 12);
      labelSvg = `<rect x="${mx - lw / 2}" y="${y - 20}" width="${lw}" height="17" rx="4" class="mm-edge-label-bg"/><text x="${mx}" y="${y - 11.5}" text-anchor="middle" dominant-baseline="central" class="mm-edge-text">${escapeHtml(item.text)}</text>`;
    }
    return `<line x1="${x1}" y1="${y}" x2="${x2}" y2="${y}" class="${cls}"${marker}/>${labelSvg}`;
  }).join("");

  return [
    `<svg class="mm-svg mm-seq" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid sequence diagram">`,
    `<defs>`,
    `<marker id="${markerId}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">`,
    `<path d="M 0 1 L 10 5 L 0 9 z" class="mm-arrow"/></marker>`,
    `<marker id="${crossId}" viewBox="0 0 10 10" refX="5" refY="5" markerWidth="7" markerHeight="7" orient="auto">`,
    `<path d="M 2 2 L 8 8 M 8 2 L 2 8" class="mm-edge"/></marker>`,
    `</defs>`,
    lifelinesSvg,
    bodySvg,
    topBoxesSvg,
    botBoxesSvg,
    `</svg>`,
  ].join("");
}

let diagramSeq = 0;

// ---------------------------------------------------------------------------
// stateDiagram / stateDiagram-v2 (reuses flowchart layout & SVG primitives)
// ---------------------------------------------------------------------------
const STATE_HEADER_RE = /^stateDiagram(?:-v2)?\s*$/i;
const STATE_ALIAS_RE = /^state\s+"([^"]+)"\s+as\s+([A-Za-z0-9_.-]+)\s*$/i;
const STATE_DESC_RE = /^([A-Za-z0-9_.-]+)\s*:\s*(.+)$/;
const STATE_EDGE_RE = /^(\[\*\]|[A-Za-z0-9_.-]+)\s*-->\s*(\[\*\]|[A-Za-z0-9_.-]+)(?:\s*:\s*(.*))?$/;
const STATE_SKIP_RE = /^(?:note\b|direction\s+|classDef\b|class\b|style\b|state\s+\S+\s*\{|\}|end\b)/i;

function parseStateDiagram(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !STATE_HEADER_RE.test(lines[0])) return null;

  let dir = "TD";
  const nodes = new Map();
  const edges = [];
  let order = 0;

  function ensureState(id, label = null, shape = "rounded") {
    let n = nodes.get(id);
    if (!n) {
      n = { id, label: label !== null ? label : id, shape, order: order++ };
      nodes.set(id, n);
    } else {
      if (label !== null) n.label = label;
      if (shape && n.shape === "rounded") n.shape = shape;
    }
    return n;
  }

  for (let i = 1; i < lines.length; i++) {
    const stmt = lines[i].replace(/;\s*$/, "").trim();
    if (!stmt) continue;
    const dm = stmt.match(/^direction\s+(LR|RL|TD|TB|BT)$/i);
    if (dm) { dir = dm[1].toUpperCase() === "TB" ? "TD" : dm[1].toUpperCase(); continue; }
    if (STATE_SKIP_RE.test(stmt)) continue;

    const am = stmt.match(STATE_ALIAS_RE);
    if (am) { ensureState(am[2], am[1], "rounded"); continue; }

    const em = stmt.match(STATE_EDGE_RE);
    if (em) {
      const fromRaw = em[1];
      const toRaw = em[2];
      const label = (em[3] || "").trim();
      const fromId = fromRaw === "[*]" ? "__start__" : fromRaw;
      const toId = toRaw === "[*]" ? "__end__" : toRaw;
      if (fromRaw === "[*]") ensureState(fromId, "●", "circle");
      else ensureState(fromId);
      if (toRaw === "[*]") ensureState(toId, "◉", "circle");
      else ensureState(toId);
      edges.push({ from: fromId, to: toId, label, style: "solid", arrow: true });
      continue;
    }

    const dsm = stmt.match(STATE_DESC_RE);
    if (dsm) { ensureState(dsm[1], dsm[2].trim(), "rounded"); }
  }

  if (nodes.size === 0) return null;
  return { dir, nodes: Array.from(nodes.values()), edges };
}

function nonEmptyLines(source) {
  const out = [];
  for (const rl of String(source || "").replace(/\r\n/g, "\n").split("\n")) {
    const t = rl.trim();
    if (!t || t.startsWith("%%")) continue;
    out.push(t);
  }
  return out;
}

// ---------------------------------------------------------------------------
// Shared box-card layout helper for erDiagram & classDiagram
// ---------------------------------------------------------------------------
function renderCardDiagram(cards, edges, ariaLabel) {
  const headerH = 28;
  const lineH = 18;
  const padCardX = 12;
  const pad = 28;
  const hGap = 64;
  const vGap = 52;

  for (const c of cards) {
    const titleLen = Math.max(c.title.length, c.stereotype ? c.stereotype.length : 0);
    const bodyMax = c.lines.reduce((m, l) => Math.max(m, l.length), 0);
    c.w = Math.max(132, Math.max(titleLen * 7.8, bodyMax * 6.8) + padCardX * 2);
    c.headerH = c.stereotype ? headerH + 14 : headerH;
    c.h = c.headerH + (c.lines.length ? c.lines.length * lineH + 12 : 8);
  }

  // Place cards in clean grid rows (up to 3 per row) or layered by edge direction
  const cols = Math.min(cards.length, cards.length <= 4 ? 2 : 3);
  const rows = [];
  for (let i = 0; i < cards.length; i += cols) rows.push(cards.slice(i, i + cols));

  let curY = pad;
  let maxW = 0;
  for (const row of rows) {
    let curX = pad;
    let rowH = 0;
    for (const c of row) {
      c.x = curX;
      c.y = curY;
      c.cx = c.x + c.w / 2;
      c.cy = c.y + c.h / 2;
      curX += c.w + hGap;
      rowH = Math.max(rowH, c.h);
    }
    maxW = Math.max(maxW, curX - hGap + pad);
    curY += rowH + vGap;
  }

  const width = Math.ceil(maxW);
  const height = Math.ceil(curY - vGap + pad);
  const cardMap = new Map(cards.map((c) => [c.id, c]));
  const markerId = `mm-card-arrow-${++diagramSeq}`;

  const edgesSvg = edges.map((e) => {
    const a = cardMap.get(e.from);
    const b = cardMap.get(e.to);
    if (!a || !b) return "";
    const sameRow = Math.abs(a.cy - b.cy) < 20;
    let x1, y1, x2, y2, d;
    if (sameRow) {
      const forward = b.cx >= a.cx;
      x1 = forward ? a.x + a.w : a.x;
      y1 = a.cy;
      x2 = forward ? b.x : b.x + b.w;
      y2 = b.cy;
      d = `M ${x1} ${y1} L ${x2} ${y2}`;
    } else {
      const forward = b.cy >= a.cy;
      x1 = a.cx;
      y1 = forward ? a.y + a.h : a.y;
      x2 = b.cx;
      y2 = forward ? b.y : b.y + b.h;
      const midY = (y1 + y2) / 2;
      d = `M ${x1} ${y1} C ${x1} ${midY}, ${x2} ${midY}, ${x2} ${y2}`;
    }
    const mx = (x1 + x2) / 2;
    const my = (y1 + y2) / 2;
    const cls = e.dashed ? "mm-edge mm-dashed" : "mm-edge";
    const marker = e.arrow ? ` marker-end="url(#${markerId})"` : "";
    let lbl = "";
    const fullLbl = [e.leftTag, e.label, e.rightTag].filter(Boolean).join(" ");
    if (fullLbl) {
      const lw = Math.max(24, fullLbl.length * 6.5 + 12);
      lbl = `<rect x="${mx - lw / 2}" y="${my - 9}" width="${lw}" height="18" rx="4" class="mm-edge-label-bg"/><text x="${mx}" y="${my}" text-anchor="middle" dominant-baseline="central" class="mm-edge-text">${escapeHtml(fullLbl)}</text>`;
    }
    return `<path d="${d}" class="${cls}"${marker}/>${lbl}`;
  }).join("");

  const cardsSvg = cards.map((c) => {
    const parts = [
      `<g class="mm-card">`,
      `<rect x="${c.x}" y="${c.y}" width="${c.w}" height="${c.h}" rx="6" class="mm-shape"/>`,
      `<line x1="${c.x}" y1="${c.y + c.headerH}" x2="${c.x + c.w}" y2="${c.y + c.headerH}" class="mm-card-divider"/>`,
    ];
    if (c.stereotype) {
      parts.push(`<text x="${c.cx}" y="${c.y + 12}" text-anchor="middle" dominant-baseline="central" class="mm-card-sub">${escapeHtml(c.stereotype)}</text>`);
      parts.push(`<text x="${c.cx}" y="${c.y + 28}" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(c.title)}</text>`);
    } else {
      parts.push(`<text x="${c.cx}" y="${c.y + c.headerH / 2}" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(c.title)}</text>`);
    }
    let ly = c.y + c.headerH + 14;
    for (const line of c.lines) {
      parts.push(`<text x="${c.x + padCardX}" y="${ly}" text-anchor="start" dominant-baseline="central" class="mm-card-field">${escapeHtml(line)}</text>`);
      ly += lineH;
    }
    parts.push(`</g>`);
    return parts.join("");
  }).join("");

  return [
    `<svg class="mm-svg mm-cards" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="${escapeHtml(ariaLabel)}">`,
    `<defs><marker id="${markerId}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">`,
    `<path d="M 0 1 L 10 5 L 0 9 z" class="mm-arrow"/></marker></defs>`,
    edgesSvg,
    cardsSvg,
    `</svg>`,
  ].join("");
}

// ---------------------------------------------------------------------------
// erDiagram
// ---------------------------------------------------------------------------
const ER_HEADER_RE = /^erDiagram\s*$/i;
const ER_REL_RE = /^([A-Za-z0-9_.-]+)\s+([|o}{]{1,2}(?:--|\.\.)[|o}{]{1,2})\s+([A-Za-z0-9_.-]+)(?:\s*:\s*(.*))?$/;

function cardToken(tok) {
  if (tok.includes("{") || tok.includes("}")) return "N";
  if (tok.includes("o")) return "0..1";
  return "1";
}

function renderErDiagram(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !ER_HEADER_RE.test(lines[0])) return "";

  const entities = new Map();
  const edges = [];
  let current = null;

  function ensureEntity(name) {
    let e = entities.get(name);
    if (!e) {
      e = { id: name, title: name, stereotype: "", lines: [] };
      entities.set(name, e);
    }
    return e;
  }

  for (let i = 1; i < lines.length; i++) {
    const stmt = lines[i];
    if (current) {
      if (stmt === "}") { current = null; continue; }
      current.lines.push(stmt.replace(/\s+/g, " "));
      continue;
    }
    const openMatch = stmt.match(/^([A-Za-z0-9_.-]+)\s*\{\s*$/);
    if (openMatch) {
      current = ensureEntity(openMatch[1]);
      continue;
    }
    const rm = stmt.match(ER_REL_RE);
    if (rm) {
      const from = rm[1];
      const op = rm[2];
      const to = rm[3];
      const label = stripQuotes((rm[4] || "").trim());
      ensureEntity(from);
      ensureEntity(to);
      const dashed = op.includes("..");
      const [leftOp, rightOp] = dashed ? op.split("..") : op.split("--");
      edges.push({
        from,
        to,
        label,
        leftTag: cardToken(leftOp),
        rightTag: cardToken(rightOp),
        dashed,
        arrow: false,
      });
    }
  }

  if (entities.size === 0) return "";
  return renderCardDiagram(Array.from(entities.values()), edges, "Mermaid ER diagram");
}

// ---------------------------------------------------------------------------
// classDiagram
// ---------------------------------------------------------------------------
const CLASS_HEADER_RE = /^classDiagram\s*$/i;
const CLASS_REL_RE = /^([A-Za-z0-9_.-]+)\s*(<\|--|--\|>|<\|\.\.|\.\.\|>|\*--|--\*|o--|--o|-->|<--|\.\.>|\.\.|--)\s*([A-Za-z0-9_.-]+)(?:\s*:\s*(.*))?$/;

function renderClassDiagram(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !CLASS_HEADER_RE.test(lines[0])) return "";

  const classes = new Map();
  const edges = [];
  let current = null;

  function ensureClass(name) {
    let c = classes.get(name);
    if (!c) {
      c = { id: name, title: name, stereotype: "", lines: [] };
      classes.set(name, c);
    }
    return c;
  }

  for (let i = 1; i < lines.length; i++) {
    const stmt = lines[i];
    if (current) {
      if (stmt === "}") { current = null; continue; }
      const st = stmt.match(/^<<(.+)>>$/);
      if (st) { current.stereotype = `«${st[1].trim()}»`; continue; }
      current.lines.push(stmt);
      continue;
    }
    const openMatch = stmt.match(/^class\s+([A-Za-z0-9_.-]+)(?:\s+\{)?\s*$/i);
    if (openMatch) {
      const cls = ensureClass(openMatch[1]);
      if (stmt.trim().endsWith("{")) current = cls;
      continue;
    }
    const memberMatch = stmt.match(/^([A-Za-z0-9_.-]+)\s*:\s*(.+)$/);
    const rm = stmt.match(CLASS_REL_RE);
    if (rm) {
      const from = rm[1];
      const op = rm[2];
      const to = rm[3];
      const label = (rm[4] || "").trim();
      ensureClass(from);
      ensureClass(to);
      edges.push({
        from,
        to,
        label,
        leftTag: "",
        rightTag: "",
        dashed: op.includes(".."),
        arrow: op.includes(">") || op.includes("<"),
      });
      continue;
    }
    if (memberMatch) {
      ensureClass(memberMatch[1]).lines.push(memberMatch[2].trim());
    }
  }

  if (classes.size === 0) return "";
  return renderCardDiagram(Array.from(classes.values()), edges, "Mermaid class diagram");
}

// ---------------------------------------------------------------------------
// gitGraph
// ---------------------------------------------------------------------------
const GIT_HEADER_RE = /^gitGraph\s*$/i;
const GIT_COLORS = ["var(--accent)", "#22c55e", "#f59e0b", "#a855f7", "#ec4899"];

function renderGitGraph(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !GIT_HEADER_RE.test(lines[0])) return "";

  const branchIdx = new Map([["main", 0]]);
  const branchHead = new Map([["main", -1]]);
  const branches = ["main"];
  const commits = [];
  let curBranch = "main";

  for (let i = 1; i < lines.length; i++) {
    const stmt = lines[i];
    const bm = stmt.match(/^branch\s+([A-Za-z0-9_./-]+)/i);
    if (bm) {
      const b = bm[1];
      if (!branchIdx.has(b)) {
        branchIdx.set(b, branches.length);
        branches.push(b);
        branchHead.set(b, branchHead.get(curBranch) ?? -1);
      }
      curBranch = b;
      continue;
    }
    const cm = stmt.match(/^(?:checkout|switch)\s+([A-Za-z0-9_./-]+)/i);
    if (cm && branchIdx.has(cm[1])) {
      curBranch = cm[1];
      continue;
    }
    const mm = stmt.match(/^merge\s+([A-Za-z0-9_./-]+)/i);
    if (mm) {
      const from = mm[1];
      const tagM = stmt.match(/tag:\s*"([^"]+)"/i);
      const idM = stmt.match(/id:\s*"([^"]+)"/i);
      const idx = commits.length;
      const parents = [];
      if ((branchHead.get(curBranch) ?? -1) >= 0) parents.push(branchHead.get(curBranch));
      if ((branchHead.get(from) ?? -1) >= 0) parents.push(branchHead.get(from));
      commits.push({ idx, branch: curBranch, row: branchIdx.get(curBranch), label: idM ? idM[1] : "", tag: tagM ? tagM[1] : "", parents, merge: true });
      branchHead.set(curBranch, idx);
      continue;
    }
    if (/^commit\b/i.test(stmt)) {
      const idM = stmt.match(/id:\s*"([^"]+)"/i);
      const tagM = stmt.match(/tag:\s*"([^"]+)"/i);
      const idx = commits.length;
      const parents = [];
      if ((branchHead.get(curBranch) ?? -1) >= 0) parents.push(branchHead.get(curBranch));
      commits.push({ idx, branch: curBranch, row: branchIdx.get(curBranch), label: idM ? idM[1] : "", tag: tagM ? tagM[1] : "", parents, merge: false });
      branchHead.set(curBranch, idx);
    }
  }

  if (commits.length === 0) return "";
  const leftPad = 104;
  const topPad = 36;
  const colGap = 56;
  const rowGap = 40;
  const width = Math.ceil(leftPad + commits.length * colGap + 36);
  const height = Math.ceil(topPad + branches.length * rowGap + 24);

  const branchLines = branches.map((b, r) => {
    const y = topPad + r * rowGap;
    const color = GIT_COLORS[r % GIT_COLORS.length];
    return [
      `<text x="12" y="${y}" text-anchor="start" dominant-baseline="central" class="mm-git-branch" fill="${color}">${escapeHtml(b)}</text>`,
      `<line x1="${leftPad}" y1="${y}" x2="${width - 20}" y2="${y}" class="mm-seq-lifeline"/>`,
    ].join("");
  }).join("");

  const edgesSvg = commits.flatMap((c) => {
    const x2 = leftPad + c.idx * colGap + 14;
    const y2 = topPad + c.row * rowGap;
    return c.parents.map((pIdx) => {
      const p = commits[pIdx];
      const x1 = leftPad + p.idx * colGap + 14;
      const y1 = topPad + p.row * rowGap;
      const color = GIT_COLORS[c.merge && p.row !== c.row ? p.row % GIT_COLORS.length : c.row % GIT_COLORS.length];
      if (y1 === y2) return `<line x1="${x1}" y1="${y1}" x2="${x2}" y2="${y2}" stroke="${color}" stroke-width="2" fill="none"/>`;
      const mx = (x1 + x2) / 2;
      return `<path d="M ${x1} ${y1} C ${mx} ${y1}, ${mx} ${y2}, ${x2} ${y2}" stroke="${color}" stroke-width="2" fill="none"/>`;
    });
  }).join("");

  const nodesSvg = commits.map((c) => {
    const x = leftPad + c.idx * colGap + 14;
    const y = topPad + c.row * rowGap;
    const color = GIT_COLORS[c.row % GIT_COLORS.length];
    let extra = "";
    if (c.label) extra += `<text x="${x}" y="${y + 18}" text-anchor="middle" dominant-baseline="central" class="mm-edge-text">${escapeHtml(c.label)}</text>`;
    if (c.tag) {
      const tw = Math.max(28, c.tag.length * 6.4 + 10);
      extra += `<rect x="${x - tw / 2}" y="${y - 26}" width="${tw}" height="16" rx="4" class="mm-edge-label-bg"/><text x="${x}" y="${y - 18}" text-anchor="middle" dominant-baseline="central" class="mm-edge-text">${escapeHtml(c.tag)}</text>`;
    }
    return `<circle cx="${x}" cy="${y}" r="${c.merge ? 7 : 6}" fill="${color}" stroke="var(--log-bg)" stroke-width="2"/>${extra}`;
  }).join("");

  return `<svg class="mm-svg mm-git" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid git graph">${branchLines}${edgesSvg}${nodesSvg}</svg>`;
}

// ---------------------------------------------------------------------------
// pie
// ---------------------------------------------------------------------------
const PIE_HEADER_RE = /^pie(?:\s+showData)?(?:\s+title\s+(.+))?\s*$/i;
const PIE_COLORS = ["var(--accent)", "#22c55e", "#f59e0b", "#a855f7", "#ec4899", "#06b6d4", "#ef4444", "#84cc16"];

function renderPie(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length) return "";
  const hm = lines[0].match(PIE_HEADER_RE);
  if (!hm) return "";

  const showData = /^pie\s+showData\b/i.test(lines[0]);
  let title = hm[1] ? hm[1].trim() : "";
  const items = [];
  for (let i = 1; i < lines.length; i++) {
    const tm = lines[i].match(/^title\s+(.+)$/i);
    if (tm) { title = tm[1].trim(); continue; }
    const im = lines[i].match(/^"([^"]+)"\s*:\s*([0-9]+(?:\.[0-9]+)?)$/);
    if (im) items.push({ label: im[1], val: Number(im[2]) });
  }
  const total = items.reduce((s, it) => s + it.val, 0);
  if (!items.length || total <= 0) return "";

  const r = 74;
  const cx = 104;
  const cy = (title ? 34 : 18) + r;
  let angle = -Math.PI / 2;
  const slices = items.map((it, idx) => {
    const frac = it.val / total;
    const end = angle + frac * Math.PI * 2;
    const x1 = cx + r * Math.cos(angle);
    const y1 = cy + r * Math.sin(angle);
    const x2 = cx + r * Math.cos(end);
    const y2 = cy + r * Math.sin(end);
    const large = frac > 0.5 ? 1 : 0;
    const color = PIE_COLORS[idx % PIE_COLORS.length];
    const d = items.length === 1
      ? `M ${cx} ${cy - r} A ${r} ${r} 0 1 1 ${cx - 0.01} ${cy - r} Z`
      : `M ${cx} ${cy} L ${x1} ${y1} A ${r} ${r} 0 ${large} 1 ${x2} ${y2} Z`;
    angle = end;
    return `<path d="${d}" fill="${color}" stroke="var(--log-bg)" stroke-width="1.5"/>`;
  }).join("");

  const legendX = cx + r + 28;
  let ly = (title ? 44 : 28);
  let maxLegW = 0;
  const legend = items.map((it, idx) => {
    const pct = `${((it.val / total) * 100).toFixed(1)}%`;
    const txt = showData ? `${it.label} (${it.val}, ${pct})` : `${it.label} (${pct})`;
    maxLegW = Math.max(maxLegW, txt.length * 6.8 + 20);
    const color = PIE_COLORS[idx % PIE_COLORS.length];
    const g = `<rect x="${legendX}" y="${ly - 5}" width="10" height="10" rx="2" fill="${color}"/><text x="${legendX + 16}" y="${ly}" text-anchor="start" dominant-baseline="central" class="mm-label">${escapeHtml(txt)}</text>`;
    ly += 22;
    return g;
  }).join("");

  const width = Math.ceil(legendX + maxLegW + 24);
  const height = Math.ceil(Math.max(cy + r + 20, ly + 12));
  const titleSvg = title ? `<text x="${width / 2}" y="18" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(title)}</text>` : "";
  return `<svg class="mm-svg mm-pie" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid pie chart">${titleSvg}${slices}${legend}</svg>`;
}

// ---------------------------------------------------------------------------
// xychart-beta
// ---------------------------------------------------------------------------
const XY_HEADER_RE = /^xychart(?:-beta)?\s*$/i;

function parseBracketList(raw) {
  return raw.split(",").map((s) => stripQuotes(s.trim())).filter((s) => s !== "");
}

function renderXYChart(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !XY_HEADER_RE.test(lines[0])) return "";

  let title = "";
  let xLabels = [];
  let yTitle = "";
  let yMin = null;
  let yMax = null;
  const series = [];

  for (let i = 1; i < lines.length; i++) {
    const line = lines[i];
    const tm = line.match(/^title\s+(.+)$/i);
    if (tm) { title = stripQuotes(tm[1]); continue; }
    const xm = line.match(/^x-axis(?:\s+"[^"]*")?\s*\[([^\]]*)\]$/i);
    if (xm) { xLabels = parseBracketList(xm[1]); continue; }
    const ym = line.match(/^y-axis(?:\s+"([^"]*)")?(?:\s+(-?\d+(?:\.\d+)?)\s*-->\s*(-?\d+(?:\.\d+)?))?$/i);
    if (ym) {
      if (ym[1]) yTitle = ym[1].trim();
      if (ym[2] !== undefined && ym[3] !== undefined) {
        yMin = Number(ym[2]);
        yMax = Number(ym[3]);
      }
      continue;
    }
    const sm = line.match(/^(bar|line)\s*\[([^\]]*)\]$/i);
    if (sm) {
      const vals = sm[2].split(",").map((v) => Number(v.trim())).filter((n) => Number.isFinite(n));
      if (vals.length) series.push({ type: sm[1].toLowerCase(), vals });
    }
  }

  if (!series.length) return "";
  const count = Math.max(xLabels.length, ...series.map((s) => s.vals.length));
  if (count <= 0) return "";
  if (!xLabels.length) xLabels = Array.from({ length: count }, (_, i) => String(i + 1));

  const allVals = series.flatMap((s) => s.vals);
  if (yMin === null) yMin = Math.min(0, ...allVals);
  if (yMax === null) yMax = Math.max(10, ...allVals);
  if (yMax <= yMin) yMax = yMin + 10;

  const padL = yTitle ? 66 : 48;
  const padR = 24;
  const padT = title ? 40 : 22;
  const padB = 38;
  const plotW = Math.max(260, count * 64);
  const plotH = 190;
  const width = padL + plotW + padR;
  const height = padT + plotH + padB;
  const yOf = (v) => padT + plotH - ((v - yMin) / (yMax - yMin)) * plotH;
  const stepX = plotW / count;

  let grid = "";
  const ticks = 4;
  for (let t = 0; t <= ticks; t++) {
    const val = yMin + ((yMax - yMin) * t) / ticks;
    const y = yOf(val);
    grid += `<line x1="${padL}" y1="${y}" x2="${padL + plotW}" y2="${y}" class="mm-seq-lifeline"/>`;
    grid += `<text x="${padL - 8}" y="${y}" text-anchor="end" dominant-baseline="central" class="mm-card-sub">${Number.isInteger(val) ? val : val.toFixed(1)}</text>`;
  }

  const axes = `<line x1="${padL}" y1="${padT}" x2="${padL}" y2="${padT + plotH}" class="mm-edge"/><line x1="${padL}" y1="${padT + plotH}" x2="${padL + plotW}" y2="${padT + plotH}" class="mm-edge"/>`;
  const xText = xLabels.slice(0, count).map((lbl, i) => `<text x="${padL + stepX * i + stepX / 2}" y="${padT + plotH + 18}" text-anchor="middle" dominant-baseline="central" class="mm-card-sub">${escapeHtml(lbl)}</text>`).join("");
  const yTitleSvg = yTitle ? `<text x="16" y="${padT + plotH / 2}" text-anchor="middle" dominant-baseline="central" transform="rotate(-90 16 ${padT + plotH / 2})" class="mm-card-sub">${escapeHtml(yTitle)}</text>` : "";
  const titleSvg = title ? `<text x="${width / 2}" y="18" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(title)}</text>` : "";

  const barSeries = series.filter((s) => s.type === "bar");
  const barGroupW = stepX * 0.6;
  const barW = barSeries.length ? barGroupW / barSeries.length : 0;
  let barsSvg = "";
  let linesSvg = "";
  let barIdx = 0;

  series.forEach((s, si) => {
    const color = PIE_COLORS[si % PIE_COLORS.length];
    if (s.type === "bar") {
      const offset = (stepX - barGroupW) / 2 + barIdx * barW;
      barsSvg += s.vals.map((v, i) => {
        const bx = padL + stepX * i + offset;
        const y0 = yOf(Math.max(yMin, 0));
        const yv = yOf(v);
        const by = Math.min(y0, yv);
        const bh = Math.max(1, Math.abs(y0 - yv));
        return `<rect x="${bx + 1}" y="${by}" width="${Math.max(2, barW - 2)}" height="${bh}" rx="2" fill="${color}" opacity="0.88"/>`;
      }).join("");
      barIdx++;
    } else {
      const pts = s.vals.map((v, i) => [padL + stepX * i + stepX / 2, yOf(v)]);
      const poly = pts.map(([x, y]) => `${x},${y}`).join(" ");
      linesSvg += `<polyline points="${poly}" fill="none" stroke="${color}" stroke-width="2.2" stroke-linejoin="round" stroke-linecap="round"/>`;
      linesSvg += pts.map(([x, y]) => `<circle cx="${x}" cy="${y}" r="3.5" fill="${color}" stroke="var(--log-bg)" stroke-width="1.5"/>`).join("");
    }
  });

  return `<svg class="mm-svg mm-xy" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid XY chart">${titleSvg}${grid}${axes}${barsSvg}${linesSvg}${xText}${yTitleSvg}</svg>`;
}

// ---------------------------------------------------------------------------
// gantt
// ---------------------------------------------------------------------------
const GANTT_HEADER_RE = /^gantt\s*$/i;
const GANTT_STATUS_COLORS = { done: "#22c55e", active: "var(--accent)", crit: "#ef4444", default: "#06b6d4" };

function parseGanttDuration(tok) {
  const m = String(tok || "").trim().match(/^(\d+(?:\.\d+)?)\s*(d|w|h)?$/i);
  if (!m) return null;
  const n = Number(m[1]);
  const u = (m[2] || "d").toLowerCase();
  if (u === "w") return n * 7;
  if (u === "h") return Math.max(0.25, n / 24);
  return n;
}

function renderGantt(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !GANTT_HEADER_RE.test(lines[0])) return "";

  let title = "";
  let section = "";
  const rows = [];
  const taskEnd = new Map();
  let dayCursor = 0;
  let originMs = null;

  for (let i = 1; i < lines.length; i++) {
    const line = lines[i];
    const tm = line.match(/^title\s+(.+)$/i);
    if (tm) { title = tm[1].trim(); continue; }
    if (/^(?:dateFormat|axisFormat|excludes|todayMarker|tickInterval|weekday|click)\b/i.test(line)) continue;
    const sm = line.match(/^section\s+(.+)$/i);
    if (sm) {
      section = sm[1].trim();
      rows.push({ kind: "section", label: section });
      continue;
    }
    const colon = line.indexOf(":");
    if (colon <= 0) continue;
    const label = line.slice(0, colon).trim();
    const parts = line.slice(colon + 1).split(",").map((p) => p.trim()).filter(Boolean);
    if (!parts.length) continue;

    let status = "default";
    let id = "";
    let start = dayCursor;
    let dur = 1;
    const rest = [];

    for (const p of parts) {
      const lp = p.toLowerCase();
      if (lp === "done" || lp === "active" || lp === "crit" || lp === "milestone") {
        if (lp !== "milestone") status = lp;
      } else {
        rest.push(p);
      }
    }

    if (rest.length >= 3 && /^[A-Za-z_][\w-]*$/.test(rest[0])) {
      id = rest.shift();
    } else if (rest.length === 2 && !rest[0].startsWith("after ") && !/^\d{4}-\d{2}-\d{2}$/.test(rest[0]) && parseGanttDuration(rest[0]) === null) {
      id = rest.shift();
    }

    if (rest.length) {
      const sTok = rest[0];
      const am = sTok.match(/^after\s+([A-Za-z_][\w-]*)$/i);
      const dm = sTok.match(/^(\d{4})-(\d{2})-(\d{2})$/);
      if (am && taskEnd.has(am[1])) {
        start = taskEnd.get(am[1]);
      } else if (dm) {
        const ms = Date.UTC(Number(dm[1]), Number(dm[2]) - 1, Number(dm[3]));
        if (originMs === null) originMs = ms;
        start = (ms - originMs) / 86400000;
      }
      if (rest.length >= 2) {
        const pd = parseGanttDuration(rest[1]);
        if (pd !== null) dur = pd;
      } else if (!am && !dm) {
        const pd = parseGanttDuration(rest[0]);
        if (pd !== null) dur = pd;
      }
    }

    const end = start + Math.max(0.25, dur);
    if (id) taskEnd.set(id, end);
    dayCursor = end;
    rows.push({ kind: "task", label, start, end, status });
  }

  const tasks = rows.filter((r) => r.kind === "task");
  if (!tasks.length) return "";

  const minDay = Math.min(0, ...tasks.map((t) => t.start));
  const maxDay = Math.max(minDay + 1, ...tasks.map((t) => t.end));
  const span = maxDay - minDay;

  const labelW = 165;
  const chartW = 420;
  const padR = 24;
  const padT = title ? 42 : 24;
  const rowH = 26;
  const width = labelW + chartW + padR;
  const height = padT + rows.length * rowH + 28;
  const xOf = (d) => labelW + ((d - minDay) / span) * chartW;

  let grid = "";
  const steps = Math.min(6, Math.max(2, Math.round(span)));
  for (let i = 0; i <= steps; i++) {
    const d = minDay + (span * i) / steps;
    const x = xOf(d);
    grid += `<line x1="${x}" y1="${padT - 4}" x2="${x}" y2="${padT + rows.length * rowH}" class="mm-seq-lifeline"/>`;
    const lbl = originMs !== null
      ? new Date(originMs + d * 86400000).toISOString().slice(5, 10)
      : `D${Math.round(d)}`;
    grid += `<text x="${x}" y="${padT + rows.length * rowH + 14}" text-anchor="middle" dominant-baseline="central" class="mm-card-sub">${lbl}</text>`;
  }

  const body = rows.map((r, i) => {
    const y = padT + i * rowH;
    if (r.kind === "section") {
      return `<text x="12" y="${y + rowH / 2}" text-anchor="start" dominant-baseline="central" class="mm-card-title">${escapeHtml(r.label)}</text>`;
    }
    const bx = xOf(r.start);
    const bw = Math.max(6, xOf(r.end) - bx);
    const color = GANTT_STATUS_COLORS[r.status] || GANTT_STATUS_COLORS.default;
    return `<text x="${labelW - 10}" y="${y + rowH / 2}" text-anchor="end" dominant-baseline="central" class="mm-card-field">${escapeHtml(r.label.length > 22 ? r.label.slice(0, 21) + "…" : r.label)}</text>`
      + `<rect x="${bx}" y="${y + 5}" width="${bw}" height="${rowH - 10}" rx="4" fill="${color}" opacity="0.88"/>`;
  }).join("");

  const titleSvg = title ? `<text x="${width / 2}" y="18" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(title)}</text>` : "";
  return `<svg class="mm-svg mm-gantt" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid gantt chart">${titleSvg}${grid}${body}</svg>`;
}

// ---------------------------------------------------------------------------
// timeline
// ---------------------------------------------------------------------------
const TIMELINE_HEADER_RE = /^timeline\s*$/i;

function renderTimeline(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !TIMELINE_HEADER_RE.test(lines[0])) return "";

  let title = "";
  const items = [];
  for (let i = 1; i < lines.length; i++) {
    const line = lines[i];
    const tm = line.match(/^title\s+(.+)$/i);
    if (tm) { title = tm[1].trim(); continue; }
    if (/^section\s+/i.test(line)) continue;
    if (line.startsWith(":") && items.length) {
      const ev = line.slice(1).trim();
      if (ev) items[items.length - 1].events.push(ev);
      continue;
    }
    const parts = line.split(":").map((p) => p.trim()).filter(Boolean);
    if (parts.length) {
      items.push({ period: parts[0], events: parts.slice(1) });
    }
  }
  if (!items.length) return "";

  const colW = 160;
  const gap = 20;
  const padX = 24;
  const railY = title ? 76 : 58;
  const maxEvents = Math.max(1, ...items.map((it) => it.events.length));
  const width = padX * 2 + items.length * colW + (items.length - 1) * gap;
  const height = railY + 26 + maxEvents * 34 + 16;

  const railX1 = padX + colW / 2;
  const railX2 = width - padX - colW / 2;
  const rail = `<line x1="${railX1}" y1="${railY}" x2="${railX2}" y2="${railY}" class="mm-edge mm-thick"/>`;
  const titleSvg = title ? `<text x="${width / 2}" y="20" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(title)}</text>` : "";

  const cols = items.map((it, idx) => {
    const x = padX + idx * (colW + gap);
    const cx = x + colW / 2;
    const color = PIE_COLORS[idx % PIE_COLORS.length];
    const pill = `<rect x="${cx - 46}" y="${railY - 36}" width="92" height="24" rx="12" fill="${color}" opacity="0.9"/>`
      + `<text x="${cx}" y="${railY - 24}" text-anchor="middle" dominant-baseline="central" fill="#ffffff" font-size="11" font-weight="600">${escapeHtml(it.period)}</text>`
      + `<circle cx="${cx}" cy="${railY}" r="6" fill="${color}" stroke="var(--log-bg)" stroke-width="2"/>`;
    const evs = it.events.map((ev, ei) => {
      const ey = railY + 22 + ei * 34;
      const short = ev.length > 21 ? ev.slice(0, 20) + "…" : ev;
      return `<rect x="${x}" y="${ey}" width="${colW}" height="26" rx="6" class="mm-seq-note-bg"/>`
        + `<text x="${cx}" y="${ey + 13}" text-anchor="middle" dominant-baseline="central" class="mm-seq-note-text">${escapeHtml(short)}</text>`;
    }).join("");
    return pill + evs;
  }).join("");

  return `<svg class="mm-svg mm-timeline" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid timeline">${titleSvg}${rail}${cols}</svg>`;
}

// ---------------------------------------------------------------------------
// mindmap
// ---------------------------------------------------------------------------
const MINDMAP_HEADER_RE = /^mindmap\s*$/i;

function cleanMindmapLabel(raw) {
  let s = raw.trim();
  const pairs = [["((", "))"], ["(", ")"], ["[", "]"], ["{{", "}}"], ["{", "}"]];
  for (const [o, c] of pairs) {
    if (s.startsWith(o) && s.endsWith(c) && s.length > o.length + c.length) {
      return s.slice(o.length, s.length - c.length).trim();
    }
  }
  const m = s.match(/^[A-Za-z0-9_.-]+\s*(\(\(|\[|\(|\{)([\s\S]*?)(\)\)|\]|\)|\})$/);
  if (m) return m[2].trim();
  return s;
}

function renderMindmap(source) {
  const rawLines = String(source || "").replace(/\r\n/g, "\n").split("\n")
    .filter((l) => l.trim() && !l.trim().startsWith("%%"));
  if (!rawLines.length || !MINDMAP_HEADER_RE.test(rawLines[0].trim())) return "";

  const nodes = [];
  const stack = [];
  for (let i = 1; i < rawLines.length; i++) {
    const indent = rawLines[i].match(/^(\s*)/)[1].replace(/\t/g, "  ").length;
    const label = cleanMindmapLabel(rawLines[i]);
    if (!label) continue;
    const node = { label, indent, children: [], depth: 0, branchIdx: 0 };
    while (stack.length && stack[stack.length - 1].indent >= indent) stack.pop();
    if (stack.length) {
      const parent = stack[stack.length - 1];
      node.depth = parent.depth + 1;
      node.branchIdx = parent.depth === 0 ? parent.children.length : parent.branchIdx;
      parent.children.push(node);
    } else {
      nodes.push(node);
    }
    stack.push(node);
  }
  if (!nodes.length) return "";

  const root = nodes[0];
  let leafY = 24;
  const rowH = 34;
  const colGap = 152;
  let maxDepth = 0;

  function place(n) {
    maxDepth = Math.max(maxDepth, n.depth);
    if (!n.children.length) {
      n.y = leafY;
      leafY += rowH;
    } else {
      n.children.forEach(place);
      n.y = (n.children[0].y + n.children[n.children.length - 1].y) / 2;
    }
    n.x = 76 + n.depth * colGap;
  }
  place(root);

  const width = 76 + maxDepth * colGap + 120;
  const height = Math.max(120, leafY + 12);
  let edges = "";
  let shapes = "";

  function draw(n) {
    const color = n.depth === 0 ? "var(--accent)" : PIE_COLORS[n.branchIdx % PIE_COLORS.length];
    const w = Math.max(76, Math.min(136, n.label.length * 7.2 + 22));
    const h = n.depth === 0 ? 32 : 24;
    for (const ch of n.children) {
      const cc = PIE_COLORS[ch.branchIdx % PIE_COLORS.length];
      const mx = (n.x + w / 2 + ch.x - 42) / 2;
      edges += `<path d="M ${n.x + w / 2} ${n.y} C ${mx} ${n.y}, ${mx} ${ch.y}, ${ch.x - 42} ${ch.y}" fill="none" stroke="${cc}" stroke-width="1.6" opacity="0.8"/>`;
      draw(ch);
    }
    const short = n.label.length > 16 ? n.label.slice(0, 15) + "…" : n.label;
    shapes += `<rect x="${n.x - w / 2}" y="${n.y - h / 2}" width="${w}" height="${h}" rx="${n.depth === 0 ? 16 : 6}" fill="${n.depth === 0 ? color : "var(--bg-2)"}" stroke="${color}" stroke-width="1.5"/>`
      + `<text x="${n.x}" y="${n.y}" text-anchor="middle" dominant-baseline="central" fill="${n.depth === 0 ? "#ffffff" : "var(--text)"}" font-size="11" font-weight="${n.depth === 0 ? 600 : 500}">${escapeHtml(short)}</text>`;
  }
  draw(root);

  return `<svg class="mm-svg mm-mindmap" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid mindmap">${edges}${shapes}</svg>`;
}

// ---------------------------------------------------------------------------
// quadrantChart
// ---------------------------------------------------------------------------
const QUAD_HEADER_RE = /^quadrantChart\s*$/i;

function renderQuadrantChart(source) {
  const lines = nonEmptyLines(source);
  if (!lines.length || !QUAD_HEADER_RE.test(lines[0])) return "";

  let title = "";
  let xLow = "", xHigh = "";
  let yLow = "", yHigh = "";
  const qLabels = ["", "", "", ""];
  const points = [];

  for (let i = 1; i < lines.length; i++) {
    const line = lines[i];
    const tm = line.match(/^title\s+(.+)$/i);
    if (tm) { title = tm[1].trim(); continue; }
    const xm = line.match(/^x-axis\s+(.+?)(?:\s*-->\s*(.+))?$/i);
    if (xm) { xLow = xm[1].trim(); xHigh = (xm[2] || "").trim(); continue; }
    const ym = line.match(/^y-axis\s+(.+?)(?:\s*-->\s*(.+))?$/i);
    if (ym) { yLow = ym[1].trim(); yHigh = (ym[2] || "").trim(); continue; }
    const qm = line.match(/^quadrant-([1-4])\s+(.+)$/i);
    if (qm) { qLabels[Number(qm[1]) - 1] = qm[2].trim(); continue; }
    const pm = line.match(/^([^:\[]+):\s*\[\s*([0-9]*\.?[0-9]+)\s*,\s*([0-9]*\.?[0-9]+)\s*\]$/);
    if (pm) {
      points.push({
        label: pm[1].trim(),
        x: Math.max(0, Math.min(1, Number(pm[2]))),
        y: Math.max(0, Math.min(1, Number(pm[3]))),
      });
    }
  }

  const size = 280;
  const half = size / 2;
  const padL = 44;
  const padT = title ? 40 : 22;
  const width = padL + size + 30;
  const height = padT + size + 42;
  const titleSvg = title ? `<text x="${padL + half}" y="18" text-anchor="middle" dominant-baseline="central" class="mm-card-title">${escapeHtml(title)}</text>` : "";

  const quads = `<rect x="${padL}" y="${padT}" width="${half}" height="${half}" fill="var(--accent)" opacity="0.08"/>`
    + `<rect x="${padL + half}" y="${padT}" width="${half}" height="${half}" fill="#22c55e" opacity="0.08"/>`
    + `<rect x="${padL}" y="${padT + half}" width="${half}" height="${half}" fill="#f59e0b" opacity="0.06"/>`
    + `<rect x="${padL + half}" y="${padT + half}" width="${half}" height="${half}" fill="#a855f7" opacity="0.06"/>`
    + `<rect x="${padL}" y="${padT}" width="${size}" height="${size}" fill="none" stroke="var(--border)" stroke-width="1.5"/>`
    + `<line x1="${padL + half}" y1="${padT}" x2="${padL + half}" y2="${padT + size}" class="mm-seq-lifeline"/>`
    + `<line x1="${padL}" y1="${padT + half}" x2="${padL + size}" y2="${padT + half}" class="mm-seq-lifeline"/>`;

  const qText = [
    [qLabels[1], padL + half / 2, padT + 14],
    [qLabels[0], padL + half + half / 2, padT + 14],
    [qLabels[2], padL + half / 2, padT + size - 14],
    [qLabels[3], padL + half + half / 2, padT + size - 14],
  ].filter(([t]) => t).map(([t, x, y]) => `<text x="${x}" y="${y}" text-anchor="middle" dominant-baseline="central" class="mm-card-sub">${escapeHtml(t)}</text>`).join("");

  const axes = (xLow ? `<text x="${padL + half / 2}" y="${padT + size + 18}" text-anchor="middle" class="mm-card-sub">${escapeHtml(xLow)}</text>` : "")
    + (xHigh ? `<text x="${padL + half + half / 2}" y="${padT + size + 18}" text-anchor="middle" class="mm-card-sub">${escapeHtml(xHigh)}</text>` : "")
    + (yHigh ? `<text x="16" y="${padT + half / 2}" text-anchor="middle" transform="rotate(-90 16 ${padT + half / 2})" class="mm-card-sub">${escapeHtml(yHigh)}</text>` : "")
    + (yLow ? `<text x="16" y="${padT + half + half / 2}" text-anchor="middle" transform="rotate(-90 16 ${padT + half + half / 2})" class="mm-card-sub">${escapeHtml(yLow)}</text>` : "");

  const ptsSvg = points.map((p, i) => {
    const px = padL + p.x * size;
    const py = padT + (1 - p.y) * size;
    const color = PIE_COLORS[i % PIE_COLORS.length];
    return `<circle cx="${px}" cy="${py}" r="5" fill="${color}" stroke="var(--log-bg)" stroke-width="1.5"/>`
      + `<text x="${px}" y="${py - 10}" text-anchor="middle" class="mm-card-field">${escapeHtml(p.label)}</text>`;
  }).join("");

  return `<svg class="mm-svg mm-quadrant" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid quadrant chart">${titleSvg}${quads}${qText}${axes}${ptsSvg}</svg>`;
}

// ---------------------------------------------------------------------------
// treeView / treeView-beta
// ---------------------------------------------------------------------------
const TREEVIEW_HEADER_RE = /^treeView(?:-beta)?\s*$/i;
const TREEVIEW_MAX_NODES = 300;
const TREEVIEW_BOX_RE = /^([│┃├┣└┗─━\s]+)/;

function renderTreeViewIcon(kind, x, y) {
  if (kind === "folder") {
    return `<path d="M ${x} ${y + 2} h 5 l 1.6 2 h 5.4 a 1 1 0 0 1 1 1 v 6 a 1 1 0 0 1 -1 1 h -12 a 1 1 0 0 1 -1 -1 v -8 a 1 1 0 0 1 1 -1 z" class="mm-tv-icon mm-tv-folder"/>`;
  }
  if (kind === "file") {
    return `<path d="M ${x + 2} ${y + 1.5} h 6 l 3 3 v 7.5 a 1 1 0 0 1 -1 1 h -8 a 1 1 0 0 1 -1 -1 v -9.5 a 1 1 0 0 1 1 -1 z" class="mm-tv-icon mm-tv-file"/>`
      + `<path d="M ${x + 8} ${y + 1.5} v 3 h 3" class="mm-tv-icon-fold"/>`;
  }
  return "";
}

function parseTreeViewRow(rawLine) {
  const expanded = rawLine.replace(/\t/g, "  ");
  if (!expanded.trim() || expanded.trim().startsWith("%%")) return null;

  let depthHint = 0;
  let rest = expanded;
  const boxMatch = expanded.match(TREEVIEW_BOX_RE);
  const hasBox = Boolean(boxMatch && /[├┣└┗]/.test(boxMatch[1]));
  if (hasBox) {
    const prefix = boxMatch[1];
    const branchPos = prefix.search(/[├┣└┗]/);
    depthHint = Math.max(0, branchPos) + 1;
    rest = expanded.slice(prefix.length).trim();
  } else {
    depthHint = expanded.length - expanded.trimStart().length;
    rest = expanded.trim();
  }
  if (!rest) return null;

  let note = "";
  const noteIdx = rest.indexOf("##");
  if (noteIdx >= 0) {
    note = rest.slice(noteIdx + 2).trim();
    rest = rest.slice(0, noteIdx).trim();
  }

  let highlight = false;
  rest = rest.replace(/:::([A-Za-z0-9_-]+)/g, (_, cls) => {
    if (cls.toLowerCase() === "highlight") highlight = true;
    return " ";
  }).trim();

  let explicitIcon = null;
  rest = rest.replace(/icon\(([^)]*)\)/gi, (_, name) => {
    explicitIcon = name.trim().toLowerCase();
    return " ";
  }).trim();

  const label = stripQuotes(rest.replace(/\s+/g, " ").trim());
  if (!label) return null;
  const isDir = label.endsWith("/");

  return { depthHint, label, isDir, note, highlight, explicitIcon };
}

function renderTreeView(source) {
  const rawLines = String(source || "").replace(/\r\n/g, "\n").split("\n");
  let idx = 0;
  let title = "";
  let showIcons = true;

  // Skip leading blank/comment lines
  while (idx < rawLines.length && (!rawLines[idx].trim() || rawLines[idx].trim().startsWith("%%"))) {
    idx++;
  }

  // Optional YAML frontmatter (--- ... ---)
  if (idx < rawLines.length && rawLines[idx].trim() === "---") {
    idx++;
    while (idx < rawLines.length && rawLines[idx].trim() !== "---") {
      const fm = rawLines[idx].trim();
      const tm = fm.match(/^title\s*:\s*(.+)$/i);
      if (tm) title = stripQuotes(tm[1]);
      const im = fm.match(/^showIcons\s*:\s*(true|false)\s*$/i);
      if (im) showIcons = im[1].toLowerCase() === "true";
      idx++;
    }
    if (idx < rawLines.length) idx++;
  }

  while (idx < rawLines.length && (!rawLines[idx].trim() || rawLines[idx].trim().startsWith("%%"))) {
    idx++;
  }
  if (idx >= rawLines.length || !TREEVIEW_HEADER_RE.test(rawLines[idx].trim())) return "";
  idx++;

  const nodes = [];
  const stack = [];

  for (; idx < rawLines.length; idx++) {
    if (nodes.length >= TREEVIEW_MAX_NODES) break;
    const line = rawLines[idx];
    const trimmed = line.trim();
    if (!trimmed || trimmed.startsWith("%%")) continue;
    if (nodes.length === 0 && /^title\s+(.+)$/i.test(trimmed)) {
      title = stripQuotes(trimmed.replace(/^title\s+/i, ""));
      continue;
    }

    const row = parseTreeViewRow(line);
    if (!row) continue;

    while (stack.length > 0 && stack[stack.length - 1].depthHint >= row.depthHint) {
      stack.pop();
    }
    const level = stack.length;
    const node = {
      label: row.label,
      isDir: row.isDir,
      note: row.note,
      highlight: row.highlight,
      explicitIcon: row.explicitIcon,
      level,
      parentIdx: level > 0 ? stack[stack.length - 1].nodeIdx : -1,
      children: [],
    };
    const nodeIdx = nodes.length;
    nodes.push(node);
    if (node.parentIdx >= 0) nodes[node.parentIdx].children.push(nodeIdx);
    stack.push({ depthHint: row.depthHint, nodeIdx });
  }

  if (!nodes.length) return "";

  const padX = 18;
  const padY = 14;
  const titleH = title ? 26 : 0;
  const rowH = 24;
  const indentW = 24;
  const iconSlotW = 18;

  let maxRight = 320;
  const measured = nodes.map((n) => {
    const showIcon = n.explicitIcon === "none" || n.explicitIcon === ""
      ? false
      : (n.explicitIcon !== null ? true : showIcons);
    const xBase = padX + n.level * indentW;
    const textX = xBase + (showIcon ? iconSlotW : 2);
    const labelW = Math.max(24, n.label.length * 7.1 + (n.isDir ? 4 : 0));
    const noteW = n.note ? 16 + n.note.length * 6.5 : 0;
    const right = textX + labelW + noteW + padX;
    if (right > maxRight) maxRight = right;
    return { showIcon, xBase, textX, labelW };
  });

  const width = Math.min(1100, Math.ceil(maxRight));
  const height = padY * 2 + titleH + nodes.length * rowH;
  const parts = [];

  if (title) {
    parts.push(`<text x="${padX}" y="${padY + 11}" dominant-baseline="central" class="mm-card-title">${escapeHtml(title)}</text>`);
  }

  // Draw highlight backgrounds first
  for (let i = 0; i < nodes.length; i++) {
    const n = nodes[i];
    if (!n.highlight) continue;
    const ry = padY + titleH + i * rowH + 2;
    const rx = measured[i].xBase - 4;
    const rw = width - rx - padX + 4;
    parts.push(`<rect x="${rx}" y="${ry}" width="${Math.max(40, rw)}" height="${rowH - 4}" rx="4" class="mm-tv-highlight"/>`);
  }

  // Draw tree connector lines (parent vertical trunk + horizontal branch)
  const lineParts = [];
  for (let i = 0; i < nodes.length; i++) {
    const n = nodes[i];
    if (n.parentIdx < 0) continue;
    const pIdx = n.parentIdx;
    const xTrunk = padX + nodes[pIdx].level * indentW + 6;
    const yChild = padY + titleH + i * rowH + rowH / 2;
    const xEnd = measured[i].xBase - 3;
    const siblings = nodes[pIdx].children;
    if (siblings[siblings.length - 1] === i) {
      const yTop = padY + titleH + pIdx * rowH + rowH - 3;
      lineParts.push(`<path d="M ${xTrunk} ${yTop} V ${yChild} H ${xEnd}" class="mm-tv-line"/>`);
    } else {
      lineParts.push(`<path d="M ${xTrunk} ${yChild} H ${xEnd}" class="mm-tv-line"/>`);
    }
  }
  parts.push(lineParts.join(""));

  // Draw icons, labels, and inline ## annotations
  for (let i = 0; i < nodes.length; i++) {
    const n = nodes[i];
    const m = measured[i];
    const cy = padY + titleH + i * rowH + rowH / 2;
    if (m.showIcon) {
      const iconKind = n.explicitIcon === "folder" || (!n.explicitIcon && n.isDir) ? "folder" : "file";
      parts.push(renderTreeViewIcon(iconKind, m.xBase, cy - 7));
    }
    const cls = n.isDir ? "mm-tv-label mm-tv-dir" : "mm-tv-label";
    parts.push(`<text x="${m.textX}" y="${cy}" dominant-baseline="central" class="${cls}">${escapeHtml(n.label)}</text>`);
    if (n.note) {
      const noteX = m.textX + m.labelW + 12;
      parts.push(`<text x="${noteX.toFixed(1)}" y="${cy}" dominant-baseline="central" class="mm-tv-note">${escapeHtml(n.note)}</text>`);
    }
  }

  return `<svg class="mm-svg mm-treeview" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid tree view">${parts.join("")}</svg>`;
}

/**
 * Renders common Mermaid developer diagrams into a safe inline SVG string:
 * flowchart/graph, sequenceDiagram, stateDiagram(-v2), erDiagram, classDiagram,
 * gitGraph, pie, xychart-beta, gantt, timeline, mindmap, quadrantChart, treeView(-beta).
 * Returns "" when syntax is unsupported so caller can fall back to a code block.
 */
export function renderMermaid(source) {
  const seq = parseSequence(source);
  if (seq) return renderSequence(seq);

  const er = renderErDiagram(source);
  if (er) return er;

  const cls = renderClassDiagram(source);
  if (cls) return cls;

  const git = renderGitGraph(source);
  if (git) return git;

  const pie = renderPie(source);
  if (pie) return pie;

  const xy = renderXYChart(source);
  if (xy) return xy;

  const gantt = renderGantt(source);
  if (gantt) return gantt;

  const tl = renderTimeline(source);
  if (tl) return tl;

  const mm = renderMindmap(source);
  if (mm) return mm;

  const quad = renderQuadrantChart(source);
  if (quad) return quad;

  const tv = renderTreeView(source);
  if (tv) return tv;

  const graph = parseStateDiagram(source) || parseFlowchart(source);
  if (!graph) return "";

  const { width, height, nodeMap, isHoriz } = layoutGraph(graph);
  const markerId = `mm-arrow-${++diagramSeq}`;
  const edgesSvg = graph.edges.map((e) => renderEdgeSvg(e, nodeMap, isHoriz, markerId)).join("");
  const nodesSvg = graph.nodes.map(renderNodeSvg).join("");

  return [
    `<svg class="mm-svg" viewBox="0 0 ${width} ${height}" width="${width}" height="${height}" role="img" aria-label="Mermaid diagram">`,
    `<defs><marker id="${markerId}" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="6" markerHeight="6" orient="auto-start-reverse">`,
    `<path d="M 0 1 L 10 5 L 0 9 z" class="mm-arrow"/></marker></defs>`,
    edgesSvg,
    nodesSvg,
    `</svg>`,
  ].join("");
}
