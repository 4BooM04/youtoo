(() => {
  if (window.__youtooHookInstalled) return;
  window.__youtooHookInstalled = true;

  const ORIGIN = window.location.origin;

  function runsToText(runs) {
    if (!Array.isArray(runs)) return "";
    return runs.map((r) => (r && typeof r.text === "string" ? r.text : "")).join("").trim();
  }

  function extractPageType(run) {
    return (
      run?.navigationEndpoint?.browseEndpoint?.browseEndpointContextSupportedConfigs
        ?.browseEndpointContextMusicConfig?.pageType || ""
    );
  }

  function extractHeaderContext(root) {
    const ctx = { artist: "", album: "" };
    const header =
      root?.header?.musicDetailHeaderRenderer ||
      root?.header?.musicResponsiveHeaderRenderer ||
      findFirst(root, (o) => o?.musicDetailHeaderRenderer || o?.musicResponsiveHeaderRenderer);

    const h = header?.musicDetailHeaderRenderer || header?.musicResponsiveHeaderRenderer || header;
    if (!h) return ctx;

    const title = runsToText(h.title?.runs);
    const subtitleRuns = h.subtitle?.runs || [];
    let isAlbum = false;
    for (const r of subtitleRuns) {
      const t = (r?.text || "").trim().toLowerCase();
      if (t === "album" || t === "ep" || t === "single") {
        isAlbum = true;
      }
      const pt = extractPageType(r);
      if (pt === "MUSIC_PAGE_TYPE_ARTIST" && !ctx.artist) {
        ctx.artist = (r.text || "").trim();
      }
    }
    if (!ctx.artist && Array.isArray(h.straplineTextOne?.runs)) {
      ctx.artist = runsToText(h.straplineTextOne.runs);
    }
    if (isAlbum && title) {
      ctx.album = title;
    }
    return ctx;
  }

  function findFirst(node, predicate, depth = 0) {
    if (!node || typeof node !== "object" || depth > 12) return null;
    if (predicate(node)) return node;
    if (Array.isArray(node)) {
      for (const item of node) {
        const res = findFirst(item, predicate, depth + 1);
        if (res) return res;
      }
    } else {
      for (const key of Object.keys(node)) {
        const res = findFirst(node[key], predicate, depth + 1);
        if (res) return res;
      }
    }
    return null;
  }

  function parseTrackRenderer(item, pageCtx) {
    if (!item || typeof item !== "object") return null;

    const videoId =
      item.playlistItemData?.videoId ||
      item.overlay?.musicItemThumbnailOverlayRenderer?.content?.musicPlayButtonRenderer
        ?.playNavigationEndpoint?.watchEndpoint?.videoId ||
      item.flexColumns?.[0]?.musicResponsiveListItemFlexColumnRenderer?.text?.runs?.[0]
        ?.navigationEndpoint?.watchEndpoint?.videoId ||
      item.navigationEndpoint?.watchEndpoint?.videoId;

    if (!videoId || typeof videoId !== "string" || !/^[A-Za-z0-9_-]{11}$/.test(videoId)) {
      return null;
    }

    const cols = Array.isArray(item.flexColumns) ? item.flexColumns : [];
    const titleRuns = cols[0]?.musicResponsiveListItemFlexColumnRenderer?.text?.runs;
    const name = runsToText(titleRuns) || runsToText(item.title?.runs);
    if (!name) return null;

    const artists = [];
    let album = "";

    for (let i = 1; i < cols.length; i++) {
      const runs = cols[i]?.musicResponsiveListItemFlexColumnRenderer?.text?.runs;
      if (!Array.isArray(runs)) continue;

      for (const r of runs) {
        const text = (r?.text || "").trim();
        if (!text || text === "•" || text === "," || text === "&") continue;
        const pt = extractPageType(r);
        if (pt === "MUSIC_PAGE_TYPE_ARTIST") {
          artists.push(text);
        } else if (pt === "MUSIC_PAGE_TYPE_ALBUM") {
          if (!album) album = text;
        }
      }
    }

    // Fallback parsing for tracks where artist/album runs lack browseEndpoint pageType
    if (artists.length === 0 && cols[1]) {
      const runs = cols[1]?.musicResponsiveListItemFlexColumnRenderer?.text?.runs || [];
      const joined = runsToText(runs);
      const parts = joined.split("•").map((s) => s.trim()).filter(Boolean);
      if (parts.length > 0 && !/^\d+:\d+$/.test(parts[0]) && !/plays?$/i.test(parts[0])) {
        artists.push(parts[0]);
      }
      if (!album && parts.length > 1 && !/^\d+:\d+$/.test(parts[1]) && !/plays?$/i.test(parts[1])) {
        // Only treat as album if cols[2] didn't hold it and it's not a play count
        if (!cols[2]) {
          album = parts[1];
        }
      }
    }

    if (!album && cols[2]) {
      const col2Text = runsToText(cols[2]?.musicResponsiveListItemFlexColumnRenderer?.text?.runs);
      if (col2Text && !/^\d+:\d+$/.test(col2Text) && !/plays?$/i.test(col2Text)) {
        album = col2Text;
      }
    }

    const artist = (artists.join(", ") || pageCtx.artist || "Unknown Artist").trim();
    const resolvedAlbum = (album || pageCtx.album || "Singles").trim();

    return {
      name,
      link: videoId,
      artist,
      album: resolvedAlbum,
    };
  }

  function collectTracks(root) {
    if (!root || typeof root !== "object") return [];
    const pageCtx = extractHeaderContext(root);
    const out = [];
    const seen = new Set();

    function walk(node, depth) {
      if (!node || typeof node !== "object" || depth > 40) return;
      if (Array.isArray(node)) {
        for (const el of node) walk(el, depth + 1);
        return;
      }
      if (node.musicResponsiveListItemRenderer) {
        const track = parseTrackRenderer(node.musicResponsiveListItemRenderer, pageCtx);
        if (track && !seen.has(track.link)) {
          seen.add(track.link);
          out.push(track);
        }
      }
      for (const k of Object.keys(node)) {
        if (k === "responseContext" || k === "trackingParams") continue;
        walk(node[k], depth + 1);
      }
    }

    walk(root, 0);
    return out;
  }

  function isMetaSeparatorOrNoise(text) {
    return (
      !text ||
      text === "•" ||
      text === "," ||
      text === "&" ||
      /^\d+:\d+(:\d+)?$/.test(text) ||
      /^\d{4}$/.test(text) ||
      /\b(views?|plays?)\b/i.test(text)
    );
  }

  function parseQueueRenderer(item) {
    if (!item || typeof item !== "object") return null;

    const videoId =
      item.videoId ||
      item.navigationEndpoint?.watchEndpoint?.videoId ||
      item.selectedNavigationEndpoint?.watchEndpoint?.videoId;

    if (!videoId || typeof videoId !== "string" || !/^[A-Za-z0-9_-]{11}$/.test(videoId)) {
      return null;
    }

    const name = runsToText(item.title?.runs);
    if (!name) return null;

    const artists = [];
    let album = "";

    const longRuns = Array.isArray(item.longBylineText?.runs) ? item.longBylineText.runs : [];
    for (const r of longRuns) {
      const text = (r?.text || "").trim();
      if (!text || text === "•" || text === "," || text === "&") continue;
      const pt = extractPageType(r);
      if (pt === "MUSIC_PAGE_TYPE_ARTIST") {
        artists.push(text);
      } else if (pt === "MUSIC_PAGE_TYPE_ALBUM") {
        if (!album) album = text;
      }
    }

    if (artists.length === 0) {
      const shortRuns = Array.isArray(item.shortBylineText?.runs) ? item.shortBylineText.runs : [];
      for (const r of shortRuns) {
        const text = (r?.text || "").trim();
        if (!text || text === "•" || text === "," || text === "&") continue;
        const pt = extractPageType(r);
        if (pt === "MUSIC_PAGE_TYPE_ARTIST") {
          artists.push(text);
        }
      }
      if (artists.length === 0 && shortRuns.length > 0) {
        const shortText = runsToText(shortRuns).split("•")[0].trim();
        if (!isMetaSeparatorOrNoise(shortText)) {
          artists.push(shortText);
        }
      }
    }

    if (longRuns.length > 0 && (artists.length === 0 || !album)) {
      const parts = runsToText(longRuns)
        .split("•")
        .map((s) => s.trim())
        .filter(Boolean);
      if (artists.length === 0 && parts[0] && !isMetaSeparatorOrNoise(parts[0])) {
        artists.push(parts[0]);
      }
      if (!album && parts[1] && !isMetaSeparatorOrNoise(parts[1])) {
        album = parts[1];
      }
    }

    return {
      name,
      link: videoId,
      artist: (artists.join(", ") || "Unknown Artist").trim(),
      album: (album || "Singles").trim(),
    };
  }

  function collectQueueTracks(root) {
    if (!root || typeof root !== "object") return [];
    const out = [];
    const seen = new Set();

    function walk(node, depth) {
      if (!node || typeof node !== "object" || depth > 40) return;
      if (Array.isArray(node)) {
        for (const el of node) walk(el, depth + 1);
        return;
      }
      if (node.playlistPanelVideoRenderer) {
        const track = parseQueueRenderer(node.playlistPanelVideoRenderer);
        if (track && !seen.has(track.link)) {
          seen.add(track.link);
          out.push(track);
        }
      }
      for (const k of Object.keys(node)) {
        // Skip counterpart (alternate video/audio version inside playlistPanelVideoWrapperRenderer)
        if (k === "responseContext" || k === "trackingParams" || k === "counterpart") continue;
        walk(node[k], depth + 1);
      }
    }

    walk(root, 0);
    return out;
  }

  function scanQueueFromDom() {
    const out = [];
    const seen = new Set();
    const addTrack = (track) => {
      if (track && !seen.has(track.link)) {
        seen.add(track.link);
        out.push(track);
      }
    };

    const playerPage = document.querySelector("ytmusic-player-page") || document;
    const queueItems = playerPage.querySelectorAll("ytmusic-player-queue-item");
    for (const el of queueItems) {
      const data = el.data || el.__data?.data || el.__dataHost?.data;
      if (data) {
        const renderer = data.playlistPanelVideoRenderer || data;
        addTrack(parseQueueRenderer(renderer));
      }
    }

    const queueEl = playerPage.querySelector("ytmusic-player-queue");
    if (queueEl) {
      const candidates = [
        queueEl.queue?.items,
        queueEl.__data?.items,
        queueEl.data?.contents,
        queueEl.__data?.data?.contents,
      ];
      for (const c of candidates) {
        if (c) {
          for (const t of collectQueueTracks(c)) addTrack(t);
        }
      }
    }

    return out;
  }

  function emitTracks(tracks, sourceTag, scope = "page") {
    if (!Array.isArray(tracks) || tracks.length === 0) return;
    window.postMessage(
      {
        source: "youtoo-page-hook",
        type: "TRACKS_CAPTURED",
        scope,
        tag: sourceTag,
        tracks,
      },
      ORIGIN
    );
  }

  function processPayload(data, sourceTag, scope = "page") {
    try {
      const tracks = scope === "queue" ? collectQueueTracks(data) : collectTracks(data);
      emitTracks(tracks, sourceTag, scope);
    } catch {
      // Never interfere with page execution
    }
  }

  // Passively intercept window.fetch without modifying requests or timing
  const origFetch = window.fetch;
  if (typeof origFetch === "function") {
    window.fetch = async function (...args) {
      const response = await origFetch.apply(this, args);
      try {
        const reqUrl = typeof args[0] === "string" ? args[0] : args[0]?.url || "";
        if (reqUrl.includes("/youtubei/v1/browse")) {
          response
            .clone()
            .json()
            .then((json) => processPayload(json, "fetch-browse", "page"))
            .catch(() => {});
        } else if (reqUrl.includes("/youtubei/v1/next")) {
          response
            .clone()
            .json()
            .then((json) => processPayload(json, "fetch-next", "queue"))
            .catch(() => {});
        }
      } catch {
        // Ignore passive inspection errors
      }
      return response;
    };
  }

  // Listen for on-demand queue scan requests from content.js (reads live Polymer data, zero network calls)
  window.addEventListener("message", (event) => {
    if (event.source !== window || event.origin !== ORIGIN) return;
    const msg = event.data;
    if (!msg || msg.source !== "youtoo-content") return;
    if (msg.type === "SCAN_QUEUE") {
      let tracks = [];
      try {
        tracks = scanQueueFromDom();
        emitTracks(tracks, "queue-dom", "queue");
      } catch {
        // Ignore
      }
      window.postMessage(
        {
          source: "youtoo-page-hook",
          type: "QUEUE_SCAN_DONE",
          requestId: msg.requestId || 0,
          count: tracks.length,
        },
        ORIGIN
      );
    }
  });

  // Also capture initial ytInitialData and SPA page transitions
  function checkInitialData(tag) {
    if (window.ytInitialData) {
      processPayload(window.ytInitialData, tag);
    }
  }

  window.addEventListener("yt-navigate-finish", () => {
    setTimeout(() => checkInitialData("navigate"), 600);
  });

  if (document.readyState === "complete" || document.readyState === "interactive") {
    setTimeout(() => checkInitialData("init"), 500);
  } else {
    window.addEventListener("DOMContentLoaded", () => {
      setTimeout(() => checkInitialData("dom"), 500);
    });
  }
})();
