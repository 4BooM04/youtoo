(() => {
  const STORAGE_KEY = "youtoo_tracks_v1";
  const MODE_STORAGE_KEY = "youtoo_mode_v1";

  let captureMode = "page"; // "page" | "queue"
  let scrollActive = false;
  let scrollTimer = null;
  let scrollCount = 0;
  let nextLongPauseAt = 24;
  let stagnantBottomCount = 0;
  let lastTrackCount = 0;
  let lastScrollHeight = 0;
  let scanReqCounter = 0;
  const pendingQueueScans = new Map();

  let writeQueue = Promise.resolve();

  chrome.storage.local.get(MODE_STORAGE_KEY).then((data) => {
    if (data[MODE_STORAGE_KEY] === "queue" || data[MODE_STORAGE_KEY] === "page") {
      captureMode = data[MODE_STORAGE_KEY];
    }
  }).catch(() => {});

  function randInt(min, max) {
    return Math.floor(Math.random() * (max - min + 1)) + min;
  }

  function isGenericArtist(name) {
    return !name || name === "Unknown Artist";
  }

  function isGenericAlbum(name) {
    return !name || name === "Singles";
  }

  function mergeTracksIntoMap(map, incoming) {
    let added = 0;
    let updated = 0;
    for (const t of incoming) {
      if (!t || !t.link || !t.name) continue;
      const existing = map[t.link];
      if (!existing) {
        map[t.link] = {
          name: t.name.trim(),
          link: t.link.trim(),
          artist: (t.artist || "Unknown Artist").trim(),
          album: (t.album || "Singles").trim(),
        };
        added++;
      } else {
        let changed = false;
        if (isGenericArtist(existing.artist) && !isGenericArtist(t.artist)) {
          existing.artist = t.artist.trim();
          changed = true;
        }
        if (isGenericAlbum(existing.album) && !isGenericAlbum(t.album)) {
          existing.album = t.album.trim();
          changed = true;
        }
        if (changed) updated++;
      }
    }
    return { added, updated };
  }

  function enqueueSave(incoming) {
    writeQueue = writeQueue.then(async () => {
      const data = await chrome.storage.local.get(STORAGE_KEY);
      const map = data[STORAGE_KEY] || {};
      const { added, updated } = mergeTracksIntoMap(map, incoming);
      if (added > 0 || updated > 0) {
        await chrome.storage.local.set({ [STORAGE_KEY]: map });
      }
    });
    return writeQueue;
  }

  function buildLibraryJson(map) {
    const artistMap = new Map();

    for (const track of Object.values(map)) {
      const artistName = track.artist || "Unknown Artist";
      const albumName = track.album || "Singles";

      if (!artistMap.has(artistName)) {
        artistMap.set(artistName, new Map());
      }
      const albumsMap = artistMap.get(artistName);
      if (!albumsMap.has(albumName)) {
        albumsMap.set(albumName, []);
      }
      albumsMap.get(albumName).push({
        name: track.name,
        link: track.link,
      });
    }

    const artists = Array.from(artistMap.entries())
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([artistName, albumsMap]) => ({
        name: artistName,
        albums: Array.from(albumsMap.entries())
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([albumName, tracks]) => ({
            album: albumName,
            tracks,
          })),
      }));

    return { artists };
  }

  function computeStats(map) {
    const lib = buildLibraryJson(map);
    let albumCount = 0;
    let trackCount = 0;
    for (const a of lib.artists) {
      albumCount += a.albums.length;
      for (const al of a.albums) {
        trackCount += al.tracks.length;
      }
    }
    return {
      artistCount: lib.artists.length,
      albumCount,
      trackCount,
    };
  }

  // Fallback: read already-rendered DOM rows if user installed/reloaded extension after page loaded
  function scanRenderedDom() {
    const items = document.querySelectorAll("ytmusic-responsive-list-item-renderer");
    if (!items.length) return [];

    const tracks = [];
    for (const row of items) {
      const titleLink = row.querySelector(".title-column a, yt-formatted-string.title a");
      const href = titleLink?.getAttribute("href") || "";
      const match = href.match(/[?&]v=([A-Za-z0-9_-]{11})/);
      if (!match) continue;
      const link = match[1];
      const name = titleLink?.textContent?.trim();
      if (!name) continue;

      const secondaryCols = row.querySelectorAll(".secondary-flex-columns yt-formatted-string");
      let artist = "Unknown Artist";
      let album = "Singles";

      if (secondaryCols[0]) {
        const artistLink = secondaryCols[0].querySelector('a[href*="channel/"]');
        artist = (artistLink?.textContent || secondaryCols[0].textContent || "").split("•")[0].trim() || artist;
      }
      if (secondaryCols[1]) {
        const albumText = secondaryCols[1].textContent?.trim();
        if (albumText && !/^\d+:\d+$/.test(albumText)) {
          album = albumText;
        }
      }

      tracks.push({ name, link, artist, album });
    }
    return tracks;
  }

  function isElementVisibleOnScreen(el) {
    if (!el) return false;
    const style = window.getComputedStyle(el);
    if (style.display === "none" || style.visibility === "hidden" || style.opacity === "0") {
      return false;
    }
    const rect = el.getBoundingClientRect();
    return (
      rect.width > 0 &&
      rect.height > 0 &&
      rect.bottom > 0 &&
      rect.top < window.innerHeight &&
      rect.right > 0 &&
      rect.left < window.innerWidth
    );
  }

  function isPlayerPageOpen() {
    // 1. Most reliable: any rendered queue item is actually visible in the viewport
    const queueItems = document.querySelectorAll("ytmusic-player-queue-item");
    for (let i = 0; i < Math.min(queueItems.length, 5); i++) {
      if (isElementVisibleOnScreen(queueItems[i])) return true;
    }

    // 2. Queue container itself is visible on screen
    const queueEl = document.querySelector("ytmusic-player-queue");
    if (isElementVisibleOnScreen(queueEl)) return true;

    // 3. Player page attributes + geometry
    const playerPage = document.querySelector("ytmusic-player-page");
    const app = document.querySelector("ytmusic-app");
    if (
      playerPage?.hasAttribute("player-page-open") ||
      playerPage?.hasAttribute("open") ||
      app?.hasAttribute("player-page-open_") ||
      app?.hasAttribute("player-page-open") ||
      app?.getAttribute("player-ui-state") === "PLAYER_PAGE_OPEN"
    ) {
      return true;
    }

    if (playerPage) {
      const rect = playerPage.getBoundingClientRect();
      if (rect.height > 150 && rect.top < window.innerHeight - 120) {
        return true;
      }
    }

    return false;
  }

  function getQueueScrollContainer() {
    const playerPage = document.querySelector("ytmusic-player-page") || document;

    // First walk up from an actual queue item to find the real scrollable ancestor
    const firstItem = playerPage.querySelector("ytmusic-player-queue-item") || document.querySelector("ytmusic-player-queue-item");
    let cur = firstItem ? firstItem.parentElement : null;
    while (cur && cur !== document.body && cur !== document.documentElement) {
      const style = window.getComputedStyle(cur);
      const oy = style.overflowY;
      if ((oy === "auto" || oy === "scroll" || oy === "overlay") && cur.scrollHeight > cur.clientHeight + 20) {
        return cur;
      }
      cur = cur.parentElement;
    }

    const directCandidates = [
      playerPage.querySelector("ytmusic-tab-renderer#tab-renderer"),
      playerPage.querySelector("#side-panel ytmusic-tab-renderer"),
      playerPage.querySelector("#side-panel"),
      playerPage.querySelector("ytmusic-player-queue #contents"),
      playerPage.querySelector("ytmusic-player-queue"),
      document.querySelector("ytmusic-player-queue"),
    ].filter(Boolean);

    for (const el of directCandidates) {
      if (el.scrollHeight > el.clientHeight + 20) {
        return el;
      }
    }

    return directCandidates[0] || null;
  }

  function requestQueueScan() {
    return new Promise((resolve) => {
      const requestId = ++scanReqCounter;
      const timer = setTimeout(() => {
        pendingQueueScans.delete(requestId);
        resolve(0);
      }, 1500);

      pendingQueueScans.set(requestId, (count) => {
        clearTimeout(timer);
        resolve(count);
      });

      window.postMessage(
        {
          source: "youtoo-content",
          type: "SCAN_QUEUE",
          requestId,
        },
        window.location.origin
      );
    });
  }

  function getScrollContainer() {
    if (captureMode === "queue") {
      return getQueueScrollContainer();
    }
    const candidates = [
      document.scrollingElement,
      document.documentElement,
      document.querySelector("ytmusic-app"),
    ].filter(Boolean);

    for (const el of candidates) {
      if (el.scrollHeight > el.clientHeight + 50) {
        return el;
      }
    }
    return document.scrollingElement || document.documentElement;
  }

  function isSpinnerActive() {
    const scopeRoot =
      captureMode === "queue"
        ? document.querySelector("ytmusic-player-page") || document
        : document;
    const spinners = scopeRoot.querySelectorAll("tp-yt-paper-spinner, tp-yt-paper-spinner-lite");
    for (const sp of spinners) {
      if (sp.hasAttribute("active") || sp.getAttribute("aria-hidden") !== "true") {
        const rect = sp.getBoundingClientRect();
        if (rect.width > 0 && rect.height > 0) return true;
      }
    }
    return false;
  }

  function stopScrolling() {
    scrollActive = false;
    if (scrollTimer) {
      clearTimeout(scrollTimer);
      scrollTimer = null;
    }
  }

  async function scrollTick() {
    if (!scrollActive) return;

    if (captureMode === "queue") {
      if (!isPlayerPageOpen() && !getQueueScrollContainer()) {
        stopScrolling();
        return;
      }
      await requestQueueScan();
      await writeQueue;
    }

    const scroller = getScrollContainer();
    if (!scroller) {
      stopScrolling();
      return;
    }
    const atBottom = scroller.scrollTop + scroller.clientHeight >= scroller.scrollHeight - 60;

    // Wait patiently if YouTube Music is currently loading the next batch
    if (isSpinnerActive()) {
      scrollTimer = setTimeout(scrollTick, randInt(1200, 2000));
      return;
    }

    const data = await chrome.storage.local.get(STORAGE_KEY);
    const currentTrackCount = Object.keys(data[STORAGE_KEY] || {}).length;

    if (atBottom) {
      if (
        scroller.scrollHeight === lastScrollHeight &&
        currentTrackCount === lastTrackCount
      ) {
        stagnantBottomCount++;
      } else {
        stagnantBottomCount = 0;
      }

      lastScrollHeight = scroller.scrollHeight;
      lastTrackCount = currentTrackCount;

      if (stagnantBottomCount >= 4) {
        stopScrolling();
        return;
      }

      // Gentle nudge near bottom to trigger intersection observer
      scroller.scrollBy({ top: randInt(120, 260), behavior: "smooth" });
      scrollTimer = setTimeout(scrollTick, randInt(1800, 3000));
      return;
    }

    stagnantBottomCount = 0;
    lastScrollHeight = scroller.scrollHeight;
    lastTrackCount = currentTrackCount;

    const step = captureMode === "queue" ? randInt(320, 620) : randInt(450, 900);
    scroller.scrollBy({ top: step, behavior: "smooth" });
    scrollCount++;

    let delay = randInt(1400, 3200);
    if (scrollCount >= nextLongPauseAt) {
      delay = randInt(4200, 7200);
      scrollCount = 0;
      nextLongPauseAt = randInt(20, 30);
    }

    scrollTimer = setTimeout(scrollTick, delay);
  }

  function startScrolling() {
    if (scrollActive) return { ok: true, scrolling: true };
    if (captureMode === "queue" && !isPlayerPageOpen() && !getQueueScrollContainer()) {
      return {
        ok: false,
        scrolling: false,
        error: "Queue not found — unfold the player queue (Up Next) first.",
      };
    }

    scrollActive = true;
    stagnantBottomCount = 0;
    scrollCount = 0;
    lastScrollHeight = 0;
    lastTrackCount = 0;

    if (captureMode === "queue") {
      requestQueueScan();
    } else {
      // Capture currently rendered rows immediately before scrolling
      const domTracks = scanRenderedDom();
      if (domTracks.length > 0) {
        enqueueSave(domTracks);
      }
    }

    scrollTick();
    return { ok: true, scrolling: true };
  }

  // Receive passive captures from page_hook.js in MAIN world
  window.addEventListener("message", (event) => {
    if (event.source !== window || event.origin !== window.location.origin) return;
    const msg = event.data;
    if (!msg || msg.source !== "youtoo-page-hook") return;

    if (msg.type === "TRACKS_CAPTURED") {
      const scope = msg.scope || "page";
      if (scope !== captureMode) return;
      if (Array.isArray(msg.tracks) && msg.tracks.length > 0) {
        enqueueSave(msg.tracks);
      }
    } else if (msg.type === "QUEUE_SCAN_DONE") {
      const cb = pendingQueueScans.get(msg.requestId);
      if (cb) {
        pendingQueueScans.delete(msg.requestId);
        cb(msg.count || 0);
      }
    }
  });

  chrome.runtime.onMessage.addListener((request, _sender, sendResponse) => {
    (async () => {
      if (request.type === "GET_STATUS") {
        await writeQueue;
        const data = await chrome.storage.local.get(STORAGE_KEY);
        const map = data[STORAGE_KEY] || {};
        sendResponse({
          ok: true,
          scrolling: scrollActive,
          mode: captureMode,
          queueOpen: isPlayerPageOpen(),
          path: window.location.pathname,
          stats: computeStats(map),
        });
      } else if (request.type === "SET_MODE") {
        const nextMode = request.mode === "queue" ? "queue" : "page";
        if (nextMode !== captureMode) {
          stopScrolling();
          captureMode = nextMode;
          await chrome.storage.local.set({ [MODE_STORAGE_KEY]: captureMode });
        }
        await writeQueue;
        const data = await chrome.storage.local.get(STORAGE_KEY);
        sendResponse({
          ok: true,
          scrolling: scrollActive,
          mode: captureMode,
          queueOpen: isPlayerPageOpen(),
          stats: computeStats(data[STORAGE_KEY] || {}),
        });
      } else if (request.type === "START_SCROLL") {
        const result = startScrolling();
        sendResponse({
          ...result,
          mode: captureMode,
          queueOpen: isPlayerPageOpen(),
        });
      } else if (request.type === "STOP_SCROLL") {
        stopScrolling();
        sendResponse({ ok: true, scrolling: false });
      } else if (request.type === "SCAN_QUEUE_NOW") {
        const prevMode = captureMode;
        captureMode = "queue";
        if (prevMode !== "queue") {
          await chrome.storage.local.set({ [MODE_STORAGE_KEY]: "queue" });
        }
        const found = await requestQueueScan();
        await writeQueue;
        const data = await chrome.storage.local.get(STORAGE_KEY);
        const open = isPlayerPageOpen();
        if (found === 0 && !open) {
          sendResponse({
            ok: false,
            error: "No queue songs found — unfold the Up Next queue first.",
            mode: captureMode,
            queueOpen: false,
            stats: computeStats(data[STORAGE_KEY] || {}),
          });
          return;
        }
        sendResponse({
          ok: true,
          found,
          mode: captureMode,
          queueOpen: open || found > 0,
          stats: computeStats(data[STORAGE_KEY] || {}),
        });
      } else if (request.type === "SCAN_DOM_NOW") {
        const domTracks = scanRenderedDom();
        if (domTracks.length > 0) {
          await enqueueSave(domTracks);
        }
        await writeQueue;
        const data = await chrome.storage.local.get(STORAGE_KEY);
        sendResponse({
          ok: true,
          stats: computeStats(data[STORAGE_KEY] || {}),
        });
      } else if (request.type === "EXPORT_JSON") {
        await writeQueue;
        const data = await chrome.storage.local.get(STORAGE_KEY);
        const lib = buildLibraryJson(data[STORAGE_KEY] || {});
        sendResponse({ ok: true, library: lib });
      } else if (request.type === "RESET_LIBRARY") {
        stopScrolling();
        await chrome.storage.local.remove(STORAGE_KEY);
        sendResponse({
          ok: true,
          scrolling: false,
          stats: { artistCount: 0, albumCount: 0, trackCount: 0 },
        });
      }
    })();
    return true;
  });
})();
