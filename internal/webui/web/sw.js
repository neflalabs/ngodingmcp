// sw.js — Service Worker for NgodingMCP Web UI.
// Bypasses API, auth, OAuth, MCP, and SSE/EventSource traffic;
// uses network-first for HTML navigation and stale-while-revalidate for static assets.

const CACHE_NAME = "ngodingmcp-static-v1";
const PRECACHE_URLS = [
  "/manifest.webmanifest",
  "/icon-192.png",
  "/icon-512.png",
  "/apple-touch-icon.png",
  "/static/favicon.svg",
];

function shouldBypass(request, url) {
  if (request.method !== "GET") return true;
  if (url.origin !== self.location.origin) return true;

  const accept = request.headers.get("accept") || "";
  if (accept.includes("text/event-stream")) return true;

  const p = url.pathname;
  if (
    p === "/mcp" ||
    p.startsWith("/mcp/") ||
    p === "/login" ||
    p === "/logout" ||
    p.startsWith("/api/") ||
    p.startsWith("/oauth/")
  ) {
    return true;
  }
  return false;
}

function isStaticAsset(url) {
  const p = url.pathname;
  return (
    p.startsWith("/static/") ||
    p === "/manifest.webmanifest" ||
    p === "/icon-192.png" ||
    p === "/icon-512.png" ||
    p === "/apple-touch-icon.png"
  );
}

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(CACHE_NAME)
      .then((cache) => cache.addAll(PRECACHE_URLS))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(
          keys
            .filter((key) => key !== CACHE_NAME)
            .map((key) => caches.delete(key))
        )
      )
      .then(() => self.clients.claim())
  );
});

self.addEventListener("fetch", (event) => {
  const { request } = event;
  const url = new URL(request.url);

  if (shouldBypass(request, url)) return;

  if (request.mode === "navigate") {
    event.respondWith(
      fetch(request).catch(() => caches.match(request))
    );
    return;
  }

  if (isStaticAsset(url)) {
    event.respondWith(
      caches.open(CACHE_NAME).then(async (cache) => {
        const cached = await cache.match(request);
        const networkPromise = fetch(request)
          .then((res) => {
            if (res && res.status === 200 && res.type === "basic") {
              cache.put(request, res.clone());
            }
            return res;
          })
          .catch(() => cached);
        return cached || networkPromise;
      })
    );
  }
});
