// sw.js — Service Worker for NgodingMCP Web UI.
// Bypasses API, auth, OAuth, MCP, and SSE/EventSource traffic;
// uses network-first for HTML navigation and stale-while-revalidate for static assets.

const CACHE_NAME = "ngodingmcp-static-__VERSION__";
const PRECACHE_URLS = /*__PRECACHE_URLS__*/[];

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
    p === "/onboarding" ||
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
      .then((cache) => Promise.allSettled(PRECACHE_URLS.map((u) => cache.add(u))))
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

async function cacheShell(cache, response) {
  if (!response || !response.ok || response.type !== "basic") return;
  const finalPath = new URL(response.url || "/", self.location.origin).pathname;
  if (finalPath !== "/") return;
  await cache.put("/", response.clone());
}

self.addEventListener("fetch", (event) => {
  const { request } = event;
  const url = new URL(request.url);

  if (shouldBypass(request, url)) return;

  if (request.mode === "navigate") {
    event.respondWith(
      fetch(request)
        .then(async (response) => {
          if (url.pathname === "/") {
            const cache = await caches.open(CACHE_NAME);
            await cacheShell(cache, response);
          }
          return response;
        })
        .catch(async () => {
          const cache = await caches.open(CACHE_NAME);
          const cached =
            (await cache.match(request, { ignoreSearch: true })) ||
            (await cache.match("/"));
          return (
            cached ||
            new Response("Offline", {
              status: 503,
              headers: { "Content-Type": "text/plain; charset=utf-8" },
            })
          );
        })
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
          .catch(
            () =>
              cached ||
              new Response("Offline", {
                status: 503,
                headers: { "Content-Type": "text/plain; charset=utf-8" },
              })
          );
        return cached || networkPromise;
      })
    );
  }
});
