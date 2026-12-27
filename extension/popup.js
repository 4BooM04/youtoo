const STORAGE_KEY = "youtoo_tracks_v1";
const MODE_STORAGE_KEY = "youtoo_mode_v1";

const elArtists = document.getElementById("stat-artists");
const elAlbums = document.getElementById("stat-albums");
const elTracks = document.getElementById("stat-tracks");
const elBadge = document.getElementById("status-badge");
const elWarning = document.getElementById("tab-warning");
const elQueueWarning = document.getElementById("queue-warning");
const elHint = document.getElementById("hint");
const btnModePage = document.getElementById("mode-page");
const btnModeQueue = document.getElementById("mode-queue");
const btnToggle = document.getElementById("btn-toggle");
const btnScanQueue = document.getElementById("btn-scan-queue");
const btnExport = document.getElementById("btn-export");
const btnExportCookies = document.getElementById("btn-export-cookies");
const btnReset = document.getElementById("btn-reset");
const elCookieStatus = document.getElementById("cookie-status");

let activeTabId = null;
let contentScriptReady = false;
let isScrolling = false;
let currentMode = "page";
let isQueueOpen = false;
let pollTimer = null;

function setStats(stats) {
  elArtists.textContent = stats?.artistCount ?? 0;
  elAlbums.textContent = stats?.albumCount ?? 0;
  elTracks.textContent = stats?.trackCount ?? 0;
  btnExport.disabled = (stats?.trackCount ?? 0) === 0;
}

function updateModeUI() {
  const isQueue = currentMode === "queue";
  btnModePage.classList.toggle("active", !isQueue);
  btnModeQueue.classList.toggle("active", isQueue);

  btnScanQueue.classList.toggle("hidden", !isQueue);
  btnScanQueue.disabled = activeTabId === null || !contentScriptReady;

  const showQueueWarning = activeTabId !== null && contentScriptReady && isQueue && !isQueueOpen;
  elQueueWarning.classList.toggle("hidden", !showQueueWarning);

  btnToggle.disabled = activeTabId === null || !contentScriptReady;
  if (isScrolling) {
    btnToggle.textContent = isQueue ? "Pause Queue Scroll" : "Pause Auto-Scroll";
  } else {
    btnToggle.textContent = isQueue ? "Auto-Scroll Playing Queue" : "Start Auto-Scroll";
  }

  elHint.textContent = isQueue
    ? "Reads songs from the unfolded Up Next queue only (ignores the page behind it). Use Capture Loaded Queue to avoid loading infinite autoplay."
    : "Passively records responses as YouTube Music loads them. Human-paced scrolling (1.4s–3.2s jitter). Zero synthetic API calls.";
}

function setScrollingState(scrolling) {
  isScrolling = Boolean(scrolling);
  elBadge.textContent = isScrolling ? "Scrolling" : "Idle";
  elBadge.className = `badge ${isScrolling ? "running" : "idle"}`;
  updateModeUI();
}

function computeStatsFromStorage(map) {
  const artists = new Map();
  let trackCount = 0;
  for (const t of Object.values(map || {})) {
    trackCount++;
    const a = t.artist || "Unknown Artist";
    const al = t.album || "Singles";
    if (!artists.has(a)) artists.set(a, new Set());
    artists.get(a).add(al);
  }
  let albumCount = 0;
  for (const set of artists.values()) albumCount += set.size;
  return { artistCount: artists.size, albumCount, trackCount };
}

function buildLibraryJsonFromStorage(map) {
  const artistMap = new Map();
  for (const t of Object.values(map || {})) {
    const artistName = t.artist || "Unknown Artist";
    const albumName = t.album || "Singles";
    if (!artistMap.has(artistName)) artistMap.set(artistName, new Map());
    const albumsMap = artistMap.get(artistName);
    if (!albumsMap.has(albumName)) albumsMap.set(albumName, []);
    albumsMap.get(albumName).push({ name: t.name, link: t.link });
  }
  return {
    artists: Array.from(artistMap.entries())
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([name, albumsMap]) => ({
        name,
        albums: Array.from(albumsMap.entries())
          .sort(([a], [b]) => a.localeCompare(b))
          .map(([album, tracks]) => ({ album, tracks })),
      })),
  };
}

async function refreshStatus() {
  const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  const isYtm = Boolean(tab?.url?.startsWith("https://music.youtube.com/"));
  activeTabId = isYtm ? tab.id : null;

  if (!isYtm) {
    contentScriptReady = false;
    elWarning.innerHTML = "Open <strong>music.youtube.com/library/songs</strong> to auto-scroll &amp; capture.";
    elWarning.classList.remove("hidden");
  }

  if (isYtm && activeTabId !== null) {
    try {
      const res = await chrome.tabs.sendMessage(activeTabId, { type: "GET_STATUS" });
      if (res?.ok) {
        contentScriptReady = true;
        elWarning.classList.add("hidden");
        currentMode = res.mode === "queue" ? "queue" : "page";
        isQueueOpen = Boolean(res.queueOpen);
        setScrollingState(res.scrolling);
        setStats(res.stats);
        return;
      }
    } catch {
      contentScriptReady = false;
      elWarning.textContent = "Reload this music.youtube.com tab once to activate the updated extension.";
      elWarning.classList.remove("hidden");
    }
  }

  const data = await chrome.storage.local.get([STORAGE_KEY, MODE_STORAGE_KEY]);
  currentMode = data[MODE_STORAGE_KEY] === "queue" ? "queue" : "page";
  isQueueOpen = false;
  setScrollingState(false);
  setStats(computeStatsFromStorage(data[STORAGE_KEY]));
}

async function switchMode(nextMode) {
  currentMode = nextMode === "queue" ? "queue" : "page";
  await chrome.storage.local.set({ [MODE_STORAGE_KEY]: currentMode });
  if (activeTabId !== null) {
    try {
      const res = await chrome.tabs.sendMessage(activeTabId, { type: "SET_MODE", mode: currentMode });
      if (res?.ok) {
        isQueueOpen = Boolean(res.queueOpen);
        setScrollingState(res.scrolling);
        setStats(res.stats);
        return;
      }
    } catch {
      // Tab might need reload
    }
  }
  updateModeUI();
}

btnModePage.addEventListener("click", () => switchMode("page"));
btnModeQueue.addEventListener("click", () => switchMode("queue"));

btnToggle.addEventListener("click", async () => {
  if (activeTabId === null) return;
  const type = isScrolling ? "STOP_SCROLL" : "START_SCROLL";
  try {
    const res = await chrome.tabs.sendMessage(activeTabId, { type });
    if (res && res.ok === false && res.error) {
      elQueueWarning.textContent = res.error;
      elQueueWarning.classList.remove("hidden");
    }
    setScrollingState(res?.scrolling);
  } catch {
    elWarning.textContent = "Reload the music.youtube.com tab once, then try again.";
    elWarning.classList.remove("hidden");
  }
});

btnScanQueue.addEventListener("click", async () => {
  if (activeTabId === null) return;
  try {
    const res = await chrome.tabs.sendMessage(activeTabId, { type: "SCAN_QUEUE_NOW" });
    if (res?.ok) {
      setStats(res.stats);
      setCookieStatus(`Captured ${res.found || 0} songs from the unfolded queue.`);
    } else if (res?.error) {
      setCookieStatus(res.error, true);
    }
  } catch {
    elWarning.textContent = "Reload the music.youtube.com tab once, then try again.";
    elWarning.classList.remove("hidden");
  }
});

btnExport.addEventListener("click", async () => {
  let library = null;
  if (activeTabId !== null) {
    try {
      const res = await chrome.tabs.sendMessage(activeTabId, { type: "EXPORT_JSON" });
      if (res?.ok) library = res.library;
    } catch {
      // fallback below
    }
  }
  if (!library) {
    const data = await chrome.storage.local.get(STORAGE_KEY);
    library = buildLibraryJsonFromStorage(data[STORAGE_KEY]);
  }

  triggerDownload("library.json", JSON.stringify(library, null, 2), "application/json");
});

const YT_AUTH_COOKIE_NAMES = new Set([
  "SID",
  "HSID",
  "SSID",
  "APISID",
  "SAPISID",
  "__Secure-1PSID",
  "__Secure-3PSID",
  "LOGIN_INFO",
]);

function triggerDownload(filename, content, mimeType) {
  const blob = new Blob([content], { type: mimeType });
  const url = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = url;
  a.download = filename;
  document.body.appendChild(a);
  a.click();
  a.remove();
  URL.revokeObjectURL(url);
}

function setCookieStatus(text, isWarning = false) {
  elCookieStatus.textContent = text;
  elCookieStatus.className = isWarning ? "banner" : "hint";
  elCookieStatus.classList.remove("hidden");
}

function formatNetscapeCookies(cookies) {
  const header = "# Netscape HTTP Cookie File\n# Exported by YouToo Extension (YouTube/Google domains only)\n\n";
  const lines = cookies.map((c) => {
    const host = (c.httpOnly ? "#HttpOnly_" : "") + c.domain;
    const includeSubdomains = c.domain.startsWith(".") ? "TRUE" : "FALSE";
    const path = c.path || "/";
    const secure = c.secure ? "TRUE" : "FALSE";
    const expiry = c.expirationDate ? String(Math.floor(c.expirationDate)) : "0";
    return [host, includeSubdomains, path, secure, expiry, c.name, c.value].join("\t");
  });
  return header + lines.join("\n") + "\n";
}

btnExportCookies.addEventListener("click", async () => {
  try {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    const storeId = tab?.cookieStoreId;
    const domains = ["youtube.com", "google.com"];
    const results = await Promise.all(
      domains.map((domain) => chrome.cookies.getAll(storeId ? { domain, storeId } : { domain }))
    );

    const deduped = new Map();
    for (const list of results) {
      for (const c of list || []) {
        const key = `${c.domain}|${c.path}|${c.name}`;
        deduped.set(key, c);
      }
    }

    const cookies = Array.from(deduped.values());
    if (!cookies.length) {
      setCookieStatus("No YouTube/Google cookies found — sign in to music.youtube.com first.", true);
      return;
    }

    const hasYouTubeAuth = cookies.some((c) => YT_AUTH_COOKIE_NAMES.has(c.name));
    const netscapeText = formatNetscapeCookies(cookies);
    triggerDownload("youtube-cookies.txt", netscapeText, "text/plain");

    if (hasYouTubeAuth) {
      setCookieStatus(`Exported ${cookies.length} YouTube/Google cookies (YT Auth OK).`);
    } else {
      setCookieStatus(`Exported ${cookies.length} cookies — sign in to YouTube first (missing auth session).`, true);
    }
  } catch (err) {
    setCookieStatus(`Cookie export failed: ${err?.message || err}`, true);
  }
});

btnReset.addEventListener("click", async () => {
  if (activeTabId !== null) {
    try {
      const res = await chrome.tabs.sendMessage(activeTabId, { type: "RESET_LIBRARY" });
      if (res?.ok) {
        setScrollingState(false);
        setStats(res.stats);
        return;
      }
    } catch {
      // fallback below
    }
  }
  await chrome.storage.local.remove(STORAGE_KEY);
  setScrollingState(false);
  setStats({ artistCount: 0, albumCount: 0, trackCount: 0 });
});

refreshStatus();
pollTimer = setInterval(refreshStatus, 1000);
window.addEventListener("unload", () => clearInterval(pollTimer));
