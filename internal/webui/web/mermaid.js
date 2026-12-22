// mermaid.js — Zero-dependency, XSS-safe SVG renderer for Mermaid flowcharts/graphs.
// Matches NgodingMCP dark/light CSS variables with graceful fallback to code blocks.

import { escapeHtml } from "./core.js";

const HEADER_RE = /^(?:flowchart|graph)\s+(LR|RL|TD|TB|BT)\s*$/i;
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

let diagramSeq = 0;

/**
 * Renders Mermaid flowchart/graph syntax into a safe inline SVG string.
 * Returns "" when syntax is unsupported so caller can fall back to a code block.
 */
export function renderMermaid(source) {
  const graph = parseFlowchart(source);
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
