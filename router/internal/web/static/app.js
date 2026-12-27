const vpnPillsEl = document.getElementById("vpn-pills");
const btnVpnRefresh = document.getElementById("btn-vpn-refresh");
const currentPathEl = document.getElementById("current-path");
const selectedDestEl = document.getElementById("selected-dest");
const destPermEl = document.getElementById("dest-perm");
const dirListEl = document.getElementById("dir-list");
const btnUp = document.getElementById("btn-up");
const btnMkdir = document.getElementById("btn-mkdir");

const dropzone = document.getElementById("dropzone");
const fileInput = document.getElementById("file-input");
const fileLabel = document.getElementById("file-label");
const diffBox = document.getElementById("diff-box");
const diffTotal = document.getElementById("diff-total");
const diffExisting = document.getElementById("diff-existing");
const diffNew = document.getElementById("diff-new");

const cookieFileInput = document.getElementById("cookie-file-input");
const cookieListEl = document.getElementById("cookie-list");
const cookiePairingHintEl = document.getElementById("cookie-pairing-hint");
const optBrowserCookies = document.getElementById("opt-browser-cookies");

const optWorkers = document.getElementById("opt-workers");
const optMinDelay = document.getElementById("opt-min-delay");
const optMaxDelay = document.getElementById("opt-max-delay");

const btnStart = document.getElementById("btn-start");
const btnPause = document.getElementById("btn-pause");
const btnResume = document.getElementById("btn-resume");
const btnCancel = document.getElementById("btn-cancel");
const btnRetry = document.getElementById("btn-retry");

const jobStateEl = document.getElementById("job-state");
const alertBox = document.getElementById("alert-box");
const progressFill = document.getElementById("progress-fill");
const stCompleted = document.getElementById("st-completed");
const stExisting = document.getElementById("st-existing");
const stQueued = document.getElementById("st-queued");
const stFailed = document.getElementById("st-failed");
const stCurrent = document.getElementById("st-current");
const workerListEl = document.getElementById("worker-list");
const trackFiltersEl = document.getElementById("track-filters");
const trackSearchEl = document.getElementById("track-search");
const trackTruncatedEl = document.getElementById("track-truncated");
const trackListEl = document.getElementById("track-list");
const cntAll = document.getElementById("cnt-all");
const cntActive = document.getElementById("cnt-active");
const cntQueued = document.getElementById("cnt-queued");
const cntCompleted = document.getElementById("cnt-completed");
const cntFailed = document.getElementById("cnt-failed");
const cntSkipped = document.getElementById("cnt-skipped");
const logView = document.getElementById("log-view");

let currentDir = "";
let parentDir = "";
let currentWritable = false;
let parsedLibrary = null;
let initialLoadDone = false;
let lastSnap = null;
let activeFilter = "all";
let searchTerm = "";
let activeVpnCount = 0;
let vpnAutoMode = false;
let storedCookies = [];

function parseBrowserCookieSpecs() {
  return (optBrowserCookies.value || "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

function updateCookiePairingHint() {
  const totalCookies = storedCookies.length + parseBrowserCookieSpecs().length;
  if (totalCookies > 0 && activeVpnCount > 0 && totalCookies !== activeVpnCount) {
    cookiePairingHintEl.textContent =
      `Tip: ${totalCookies} cookie source(s) vs ${activeVpnCount} active VPN(s). Upload ${activeVpnCount} separate cookies.txt files (1 per VPN) to pin each Google account to one consistent exit IP.`;
    cookiePairingHintEl.classList.remove("hidden");
  } else {
    cookiePairingHintEl.classList.add("hidden");
  }
}

function renderVPNPills(slots, isAuto) {
  if (typeof isAuto === "boolean") {
    vpnAutoMode = isAuto;
  }
  const autoMode = vpnAutoMode;
  vpnPillsEl.innerHTML = "";
  if (autoMode) {
    const modePill = document.createElement("span");
    modePill.className = "pill";
    modePill.textContent = "Auto VPN";
    modePill.title = "Dynamically discovers all enabled VPN clients";
    vpnPillsEl.appendChild(modePill);
  }
  if (!Array.isArray(slots) || !slots.length) {
    const pill = document.createElement("span");
    pill.className = "pill err";
    pill.textContent = autoMode ? "No enabled VPNs" : "No VPN slots";
    vpnPillsEl.appendChild(pill);
    activeVpnCount = 0;
    updateCookiePairingHint();
    return;
  }

  let verified = 0;
  for (const st of slots) {
    const pill = document.createElement("span");
    if (st.verified) {
      verified++;
      pill.className = "pill ok";
      pill.textContent = `${st.interface} ${st.exitIp}`;
    } else {
      pill.className = "pill err";
      pill.textContent = `${st.interface}: down`;
      if (st.error) pill.title = st.error;
    }
    vpnPillsEl.appendChild(pill);
  }
  activeVpnCount = verified;
  updateCookiePairingHint();
}

async function fetchVPN() {
  vpnPillsEl.innerHTML = `<span class="pill warn">Checking VPNs...</span>`;
  try {
    const res = await fetch("/api/vpn");
    const pool = await res.json();
    if (Array.isArray(pool.slots)) {
      renderVPNPills(pool.slots, Boolean(pool.auto));
    } else {
      renderVPNPills([pool]);
    }
  } catch {
    vpnPillsEl.innerHTML = `<span class="pill err">VPN check failed</span>`;
    activeVpnCount = 0;
    updateCookiePairingHint();
  }
}

function renderCookieList(files) {
  storedCookies = Array.isArray(files) ? files : [];
  cookieListEl.innerHTML = "";
  if (!storedCookies.length) {
    const empty = document.createElement("div");
    empty.className = "muted";
    empty.textContent = "No cookie files uploaded (anonymous mode).";
    cookieListEl.appendChild(empty);
    updateCookiePairingHint();
    return;
  }

  for (const f of storedCookies) {
    const row = document.createElement("div");
    row.className = "cookie-row";

    const info = document.createElement("div");
    info.className = "cookie-info";
    const nameEl = document.createElement("code");
    nameEl.textContent = f.name;
    const countEl = document.createElement("span");
    countEl.className = "muted";
    countEl.textContent = `${f.cookieCount} cookies`;
    const authEl = document.createElement("span");
    authEl.className = `pill tiny ${f.hasYouTubeAuth ? "ok" : "warn"}`;
    authEl.textContent = f.hasYouTubeAuth ? "YT Auth OK" : "No YT Auth";

    info.appendChild(nameEl);
    info.appendChild(countEl);
    info.appendChild(authEl);

    const delBtn = document.createElement("button");
    delBtn.className = "btn small danger";
    delBtn.textContent = "×";
    delBtn.title = `Delete ${f.name}`;
    delBtn.addEventListener("click", () => deleteCookieFile(f.name));

    row.appendChild(info);
    row.appendChild(delBtn);
    cookieListEl.appendChild(row);
  }
  updateCookiePairingHint();
}

async function fetchCookies() {
  try {
    const res = await fetch("/api/cookies");
    if (!res.ok) return;
    const data = await res.json();
    renderCookieList(data.files || []);
  } catch {
    // ignore transient load failure
  }
}

async function uploadCookieFiles(fileList) {
  if (!fileList || !fileList.length) return;
  const fd = new FormData();
  for (const f of fileList) {
    fd.append("files", f, f.name);
  }
  try {
    const res = await fetch("/api/cookies", { method: "POST", body: fd });
    const data = await res.json();
    if (!res.ok) {
      alert(data.error || "Cookie upload failed");
      return;
    }
    renderCookieList(data.files || []);
  } catch (err) {
    alert("Cookie upload failed: " + err.message);
  } finally {
    cookieFileInput.value = "";
  }
}

async function deleteCookieFile(name) {
  try {
    const res = await fetch(`/api/cookies/${encodeURIComponent(name)}`, { method: "DELETE" });
    const data = await res.json();
    if (!res.ok) {
      alert(data.error || "Failed to delete cookie");
      return;
    }
    renderCookieList(data.files || []);
  } catch (err) {
    alert("Failed to delete cookie: " + err.message);
  }
}

async function loadDir(path = "") {
  const qs = path ? `?path=${encodeURIComponent(path)}` : "";
  const res = await fetch(`/api/fs${qs}`);
  const data = await res.json();
  if (!res.ok) {
    alert(data.error || "Failed to list folder");
    return;
  }
  if (!initialLoadDone && !path && data.defaultDest && data.defaultDest !== data.current) {
    initialLoadDone = true;
    return loadDir(data.defaultDest);
  }
  initialLoadDone = true;

  currentDir = data.current;
  parentDir = data.parent || "";
  currentWritable = Boolean(data.writable);
  currentPathEl.textContent = currentDir;
  selectedDestEl.textContent = currentDir;
  btnUp.disabled = !parentDir;
  btnMkdir.disabled = !currentWritable;
  destPermEl.classList.toggle("hidden", currentWritable);
  if (!currentWritable) {
    destPermEl.textContent = "Read-only — select Download/music or Download";
    destPermEl.className = "pill warn";
  }
  btnStart.disabled = !parsedLibrary || !currentWritable;

  dirListEl.innerHTML = "";
  if (!data.dirs.length) {
    const empty = document.createElement("div");
    empty.style.padding = "10px";
    empty.style.color = "#8b95a5";
    empty.style.fontSize = "12px";
    empty.textContent = "No subfolders here.";
    dirListEl.appendChild(empty);
  } else {
    for (const d of data.dirs) {
      const btn = document.createElement("button");
      btn.className = "dir-item";
      btn.textContent = `📁 ${d.name}`;
      btn.addEventListener("click", () => loadDir(d.path));
      dirListEl.appendChild(btn);
    }
  }
  if (parsedLibrary) {
    await runDiff();
  }
}

async function runDiff() {
  if (!parsedLibrary || !currentDir) return;
  const res = await fetch("/api/diff", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ destDir: currentDir, library: parsedLibrary }),
  });
  const data = await res.json();
  if (!res.ok) {
    alert(data.error || "Diff failed");
    return;
  }
  diffBox.classList.remove("hidden");
  diffTotal.textContent = data.total;
  diffExisting.textContent = data.existing;
  diffNew.textContent = data.toDownload;
  btnStart.disabled = !currentWritable;
}

async function handleFile(file) {
  if (!file) return;
  try {
    const text = await file.text();
    const json = JSON.parse(text);
    if (!Array.isArray(json.artists)) {
      throw new Error("Invalid schema: missing 'artists' array");
    }
    parsedLibrary = json;
    fileLabel.textContent = `Loaded: ${file.name}`;
    await runDiff();
  } catch (err) {
    alert("Invalid library.json: " + err.message);
  }
}

function phaseClass(phase) {
  if (phase === "downloading" || phase === "completed") return "ok";
  if (phase === "extracting" || phase === "postprocessing" || phase === "tagging") return "info";
  if (phase.startsWith("waiting") || phase.startsWith("backoff") || phase.startsWith("rotating")) return "warn";
  if (phase === "failed") return "err";
  return "";
}

function isActiveTrackState(state) {
  return state === "extracting" || state === "downloading" || state === "postprocessing" || state === "tagging";
}

function renderWorkers(snap) {
  const workers = snap.workerStates || [];
  workerListEl.innerHTML = "";
  if (!workers.length) {
    const empty = document.createElement("div");
    empty.className = "muted";
    empty.textContent = "No active workers.";
    workerListEl.appendChild(empty);
    return;
  }

  for (const w of workers) {
    const card = document.createElement("div");
    card.className = "worker-card";

    const top = document.createElement("div");
    top.className = "worker-top";
    const idEl = document.createElement("strong");
    idEl.textContent = `Worker #${w.id}`;
    const badges = document.createElement("div");
    badges.className = "badge-group";
    if (w.vpn) {
      const vpnBadge = document.createElement("span");
      vpnBadge.className = "pill tiny info";
      vpnBadge.textContent = w.vpn;
      badges.appendChild(vpnBadge);
    }
    if (w.cookie) {
      const cBadge = document.createElement("span");
      cBadge.className = `pill tiny ${w.cookie === "none" ? "" : "ok"}`;
      cBadge.textContent = w.cookie;
      badges.appendChild(cBadge);
    }
    const pill = document.createElement("span");
    pill.className = `pill tiny ${phaseClass(w.phase || "idle")}`;
    pill.textContent = w.phase || "idle";
    badges.appendChild(pill);
    top.appendChild(idEl);
    top.appendChild(badges);

    const title = document.createElement("div");
    title.className = "worker-title";
    title.textContent = w.track || "Waiting for next track";

    const track = document.createElement("div");
    track.className = "mini-track";
    const fill = document.createElement("div");
    fill.className = "mini-fill";
    const pct = Math.max(0, Math.min(100, Number(w.percent) || 0));
    fill.style.width = `${pct.toFixed(1)}%`;
    track.appendChild(fill);

    const meta = document.createElement("div");
    meta.className = "worker-meta";
    const pctText = document.createElement("span");
    pctText.textContent = w.track ? `${pct.toFixed(1)}%` : "—";
    const speedText = document.createElement("span");
    const parts = [];
    if (w.speed) parts.push(w.speed);
    if (w.eta) parts.push(`ETA ${w.eta}`);
    speedText.textContent = parts.join(" · ");
    meta.appendChild(pctText);
    meta.appendChild(speedText);

    card.appendChild(top);
    card.appendChild(title);
    card.appendChild(track);
    card.appendChild(meta);
    workerListEl.appendChild(card);
  }
}

function renderTracks(snap) {
  const tracks = snap.tracks || [];
  let nActive = 0, nQueued = 0, nCompleted = 0, nFailed = 0, nSkipped = 0;
  for (const t of tracks) {
    if (isActiveTrackState(t.state)) nActive++;
    else if (t.state === "queued") nQueued++;
    else if (t.state === "completed") nCompleted++;
    else if (t.state === "failed") nFailed++;
    else if (t.state === "skipped") nSkipped++;
  }

  cntAll.textContent = tracks.length;
  cntActive.textContent = nActive;
  cntQueued.textContent = nQueued;
  cntCompleted.textContent = nCompleted;
  cntFailed.textContent = nFailed;
  cntSkipped.textContent = nSkipped + (snap.tracksTruncated || 0);

  if (snap.tracksTruncated > 0) {
    trackTruncatedEl.textContent = `${snap.tracksTruncated} existing skipped tracks hidden for large library performance.`;
    trackTruncatedEl.classList.remove("hidden");
  } else {
    trackTruncatedEl.classList.add("hidden");
  }

  const q = searchTerm.trim().toLowerCase();
  const filtered = tracks.filter((t) => {
    if (activeFilter === "active" && !isActiveTrackState(t.state)) return false;
    if (activeFilter !== "all" && activeFilter !== "active" && t.state !== activeFilter) return false;
    if (!q) return true;
    return (
      (t.track && t.track.toLowerCase().includes(q)) ||
      (t.artist && t.artist.toLowerCase().includes(q)) ||
      (t.album && t.album.toLowerCase().includes(q)) ||
      (t.link && t.link.toLowerCase().includes(q)) ||
      (t.vpn && t.vpn.toLowerCase().includes(q)) ||
      (t.cookie && t.cookie.toLowerCase().includes(q))
    );
  });

  if (activeFilter === "all") {
    filtered.sort((a, b) => {
      const rank = (s) => (isActiveTrackState(s) ? 0 : s === "failed" ? 1 : s === "queued" ? 2 : s === "completed" ? 3 : 4);
      return rank(a.state) - rank(b.state);
    });
  }

  trackListEl.innerHTML = "";
  if (!filtered.length) {
    const empty = document.createElement("div");
    empty.style.padding = "12px";
    empty.className = "muted";
    empty.textContent = tracks.length ? "No tracks match filter." : "No sync loaded yet.";
    trackListEl.appendChild(empty);
    return;
  }

  const maxRender = 300;
  const visible = filtered.slice(0, maxRender);
  for (const t of visible) {
    const row = document.createElement("div");
    row.className = "track-row";

    const main = document.createElement("div");
    main.className = "track-main";
    const nameEl = document.createElement("div");
    nameEl.className = "track-name";
    nameEl.textContent = t.track;
    const subEl = document.createElement("div");
    subEl.className = "track-sub";
    const routeTag = t.vpn || t.cookie ? ` · ${[t.vpn, t.cookie].filter(Boolean).join(" / ")}` : "";
    subEl.textContent = `${t.artist} — ${t.album} [${t.link}]${routeTag}`;
    main.appendChild(nameEl);
    main.appendChild(subEl);

    const statusCol = document.createElement("div");
    const pill = document.createElement("span");
    pill.className = `pill tiny ${phaseClass(t.state)}`;
    pill.textContent = t.state === "downloading" ? `${(Number(t.progress) || 0).toFixed(0)}%` : t.state;
    statusCol.appendChild(pill);
    if (isActiveTrackState(t.state)) {
      const bar = document.createElement("div");
      bar.className = "mini-track";
      const fill = document.createElement("div");
      fill.className = "mini-fill";
      fill.style.width = `${Math.max(0, Math.min(100, Number(t.progress) || 0)).toFixed(1)}%`;
      bar.appendChild(fill);
      statusCol.appendChild(bar);
    }

    const detailEl = document.createElement("div");
    detailEl.className = "track-detail";
    detailEl.textContent = t.detail || (t.workerId ? `Worker #${t.workerId}` : "—");

    row.appendChild(main);
    row.appendChild(statusCol);
    row.appendChild(detailEl);
    trackListEl.appendChild(row);
  }

  if (filtered.length > maxRender) {
    const more = document.createElement("div");
    more.style.padding = "8px 10px";
    more.className = "muted";
    more.textContent = `Showing first ${maxRender} of ${filtered.length} matching tracks. Use search or status filters to narrow.`;
    trackListEl.appendChild(more);
  }
}

function renderStatus(snap) {
  lastSnap = snap;
  if (Array.isArray(snap.vpnStatuses) && snap.vpnStatuses.length) {
    renderVPNPills(snap.vpnStatuses);
  }
  jobStateEl.textContent = snap.state;
  jobStateEl.className = `pill ${
    snap.state === "running"
      ? "ok"
      : snap.state === "paused"
      ? "warn"
      : snap.state === "canceled"
      ? "err"
      : ""
  }`;

  if (snap.alert) {
    alertBox.textContent = snap.alert;
    alertBox.classList.remove("hidden");
  } else {
    alertBox.classList.add("hidden");
  }

  stCompleted.textContent = snap.completed;
  stExisting.textContent = snap.existing;
  stQueued.textContent = snap.queued;
  stFailed.textContent = snap.failed;
  stCurrent.textContent = snap.current?.length ? `${snap.current.length} active` : "Idle";

  const pct = snap.queued > 0 ? Math.min(100, Math.round(((snap.completed + snap.failed) / snap.queued) * 100)) : 0;
  progressFill.style.width = `${pct}%`;

  const active = snap.state === "running" || snap.state === "paused";
  btnStart.disabled = active || !parsedLibrary || !currentWritable;
  btnPause.disabled = snap.state !== "running";
  btnPause.classList.toggle("hidden", snap.state === "paused");
  btnResume.classList.toggle("hidden", snap.state !== "paused");
  btnCancel.disabled = !active;
  btnRetry.classList.toggle("hidden", active || snap.failed === 0);

  renderWorkers(snap);
  renderTracks(snap);

  logView.textContent = (snap.logs || []).join("\n");
  logView.scrollTop = logView.scrollHeight;
}

btnVpnRefresh.addEventListener("click", fetchVPN);
btnUp.addEventListener("click", () => parentDir && loadDir(parentDir));

btnMkdir.addEventListener("click", async () => {
  const name = prompt("New folder name:");
  if (!name || !name.trim()) return;
  const res = await fetch("/api/fs/mkdir", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ parent: currentDir, name: name.trim() }),
  });
  const data = await res.json();
  if (!res.ok) {
    alert(data.error || "Failed to create folder");
    return;
  }
  await loadDir(data.path);
});

fileInput.addEventListener("change", (e) => handleFile(e.target.files[0]));
dropzone.addEventListener("dragover", (e) => {
  e.preventDefault();
  dropzone.classList.add("dragover");
});
dropzone.addEventListener("dragleave", () => dropzone.classList.remove("dragover"));
dropzone.addEventListener("drop", (e) => {
  e.preventDefault();
  dropzone.classList.remove("dragover");
  handleFile(e.dataTransfer.files[0]);
});

cookieFileInput.addEventListener("change", (e) => uploadCookieFiles(e.target.files));
optBrowserCookies.addEventListener("input", updateCookiePairingHint);

btnStart.addEventListener("click", async () => {
  if (!parsedLibrary || !currentDir) return;
  const res = await fetch("/api/sync/start", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      destDir: currentDir,
      library: parsedLibrary,
      options: {
        workers: Number(optWorkers.value) || 1,
        minDelayMs: Number(optMinDelay.value) || 2000,
        maxDelayMs: Number(optMaxDelay.value) || 5000,
        cookiesFromBrowser: parseBrowserCookieSpecs(),
      },
    }),
  });
  const data = await res.json();
  if (!res.ok) {
    alert(data.error || "Failed to start sync");
  } else {
    renderStatus(data);
  }
});

btnPause.addEventListener("click", () => fetch("/api/sync/pause", { method: "POST" }));
btnResume.addEventListener("click", () => fetch("/api/sync/resume", { method: "POST" }));
btnCancel.addEventListener("click", () => fetch("/api/sync/cancel", { method: "POST" }));
btnRetry.addEventListener("click", async () => {
  const res = await fetch("/api/sync/retry-failed", { method: "POST" });
  const data = await res.json();
  if (!res.ok) alert(data.error || "Retry failed");
});

trackFiltersEl.addEventListener("click", (e) => {
  const btn = e.target.closest(".filter-btn");
  if (!btn) return;
  activeFilter = btn.dataset.filter || "all";
  for (const el of trackFiltersEl.querySelectorAll(".filter-btn")) {
    el.classList.toggle("active", el === btn);
  }
  if (lastSnap) renderTracks(lastSnap);
});

trackSearchEl.addEventListener("input", () => {
  searchTerm = trackSearchEl.value || "";
  if (lastSnap) renderTracks(lastSnap);
});

const es = new EventSource("/api/sync/events");
es.onmessage = (e) => {
  try {
    renderStatus(JSON.parse(e.data));
  } catch {
    // ignore malformed SSE frame
  }
};

fetchVPN();
fetchCookies();
loadDir();
