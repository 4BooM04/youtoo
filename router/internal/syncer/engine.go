package syncer

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"youtoo/internal/model"
	"youtoo/internal/vpn"
)

type JobState string

const (
	StateIdle      JobState = "idle"
	StateRunning   JobState = "running"
	StatePaused    JobState = "paused"
	StateCompleted JobState = "completed"
	StateCanceled  JobState = "canceled"
)

type Options struct {
	Workers            int      `json:"workers"`
	MinDelayMs         int      `json:"minDelayMs"`
	MaxDelayMs         int      `json:"maxDelayMs"`
	SkipVPN            bool     `json:"skipVpnCheck,omitempty"`
	CookieFiles        []string `json:"cookieFiles,omitempty"`
	CookiesFromBrowser []string `json:"cookiesFromBrowser,omitempty"`
	UseStoredCookies   *bool    `json:"useStoredCookies,omitempty"`
}

func (o Options) Normalized() Options {
	if o.Workers < 1 {
		o.Workers = 1
	}
	if o.Workers > 4 {
		o.Workers = 4
	}
	if o.MinDelayMs < 500 {
		o.MinDelayMs = 2000
	}
	if o.MaxDelayMs < o.MinDelayMs {
		o.MaxDelayMs = o.MinDelayMs + 3000
	}
	return o
}

type FailedTrack struct {
	Item  model.SyncItem `json:"item"`
	Error string         `json:"error"`
}

type TrackState string

const (
	TrackSkipped        TrackState = "skipped"
	TrackQueued         TrackState = "queued"
	TrackExtracting     TrackState = "extracting"
	TrackDownloading    TrackState = "downloading"
	TrackPostprocessing TrackState = "postprocessing"
	TrackTagging        TrackState = "tagging"
	TrackCompleted      TrackState = "completed"
	TrackFailed         TrackState = "failed"
)

type WorkerStatus struct {
	ID      int     `json:"id"`
	Track   string  `json:"track,omitempty"`
	Link    string  `json:"link,omitempty"`
	VPN     string  `json:"vpn,omitempty"`
	Cookie  string  `json:"cookie,omitempty"`
	Phase   string  `json:"phase"`
	Percent float64 `json:"percent"`
	Speed   string  `json:"speed,omitempty"`
	ETA     string  `json:"eta,omitempty"`
}

type TrackStatus struct {
	Link     string     `json:"link"`
	Artist   string     `json:"artist"`
	Album    string     `json:"album"`
	Track    string     `json:"track"`
	VPN      string     `json:"vpn,omitempty"`
	Cookie   string     `json:"cookie,omitempty"`
	State    TrackState `json:"state"`
	Progress float64    `json:"progress,omitempty"`
	Detail   string     `json:"detail,omitempty"`
	WorkerID int        `json:"workerId,omitempty"`
}

type StatusSnapshot struct {
	State           JobState       `json:"state"`
	DestDir         string         `json:"destDir"`
	Options         Options        `json:"options"`
	Total           int            `json:"total"`
	Existing        int            `json:"existing"`
	Queued          int            `json:"queued"`
	Completed       int            `json:"completed"`
	Failed          int            `json:"failed"`
	Current         []string       `json:"current"`
	WorkerStates    []WorkerStatus `json:"workerStates"`
	Tracks          []TrackStatus  `json:"tracks"`
	TracksTruncated int            `json:"tracksTruncated,omitempty"`
	FailedItems     []FailedTrack  `json:"failedItems"`
	Logs            []string       `json:"logs"`
	Alert           string         `json:"alert,omitempty"`
	VPNExitIP       string         `json:"vpnExitIp,omitempty"`
	VPNStatuses     []vpn.Status   `json:"vpnStatuses,omitempty"`
	CookieCount     int            `json:"cookieCount"`
	StartedAt       *time.Time     `json:"startedAt,omitempty"`
	FinishedAt      *time.Time     `json:"finishedAt,omitempty"`
}

type Engine struct {
	vpnRunner  *vpn.Runner
	ytdlpBin   string
	ffmpegBin  string
	cacheDir   string
	cookiesDir string

	coldCacheMu  sync.Mutex
	mu           sync.Mutex
	state        JobState
	destDir      string
	options      Options
	total        int
	existing     int
	queued       int
	completed    int
	current      map[int]string
	workerStates map[int]WorkerStatus
	tracks       []TrackStatus
	trackIndex   map[string]int
	lastEmit     map[int]time.Time
	failedItems  []FailedTrack
	logs         []string
	alert        string
	vpnExitIP    string
	vpnStatuses  []vpn.Status
	cookieCount   int
	vpnCooldown   map[string]time.Time
	vpnFailStreak map[string]int
	startedAt     *time.Time
	finishedAt   *time.Time
	botStreak    int

	cancelFunc context.CancelFunc
	pauseCond  *sync.Cond
	subs       map[chan StatusSnapshot]struct{}
	closedCh   chan struct{}
	closeOnce  sync.Once
}

func NewEngine(runner *vpn.Runner, ytdlpBin, ffmpegBin, cacheDir, cookiesDir string) *Engine {
	if ytdlpBin == "" {
		ytdlpBin = "yt-dlp"
	}
	if ffmpegBin == "" {
		ffmpegBin = "ffmpeg"
	}
	if cacheDir == "" {
		cacheDir = filepath.Join(os.TempDir(), "youtoo-cache")
	}
	e := &Engine{
		vpnRunner:    runner,
		ytdlpBin:     ytdlpBin,
		ffmpegBin:    ffmpegBin,
		cacheDir:     cacheDir,
		cookiesDir:   cookiesDir,
		state:        StateIdle,
		current:      make(map[int]string),
		workerStates: make(map[int]WorkerStatus),
		trackIndex:   make(map[string]int),
		lastEmit:      make(map[int]time.Time),
		vpnCooldown:   make(map[string]time.Time),
		vpnFailStreak: make(map[string]int),
		subs:          make(map[chan StatusSnapshot]struct{}),
		closedCh:     make(chan struct{}),
	}
	e.pauseCond = sync.NewCond(&e.mu)
	return e
}

func (e *Engine) Close() {
	e.closeOnce.Do(func() {
		close(e.closedCh)
	})
}

func (e *Engine) Closed() <-chan struct{} {
	return e.closedCh
}

func (e *Engine) Subscribe() chan StatusSnapshot {
	ch := make(chan StatusSnapshot, 16)
	e.mu.Lock()
	e.subs[ch] = struct{}{}
	snap := e.snapshotLocked()
	e.mu.Unlock()
	ch <- snap
	return ch
}

func (e *Engine) Unsubscribe(ch chan StatusSnapshot) {
	e.mu.Lock()
	delete(e.subs, ch)
	e.mu.Unlock()
	close(ch)
}

func (e *Engine) Snapshot() StatusSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.snapshotLocked()
}

func (e *Engine) snapshotLocked() StatusSnapshot {
	cur := make([]string, 0, len(e.current))
	for _, v := range e.current {
		cur = append(cur, v)
	}
	workers := make([]WorkerStatus, 0, len(e.workerStates))
	for _, ws := range e.workerStates {
		workers = append(workers, ws)
	}
	sort.Slice(workers, func(i, j int) bool {
		return workers[i].ID < workers[j].ID
	})

	var tracksCopy []TrackStatus
	truncated := 0
	if len(e.tracks) <= 1000 {
		tracksCopy = make([]TrackStatus, len(e.tracks))
		copy(tracksCopy, e.tracks)
	} else {
		tracksCopy = make([]TrackStatus, 0, e.queued)
		for _, t := range e.tracks {
			if t.State == TrackSkipped {
				truncated++
				continue
			}
			tracksCopy = append(tracksCopy, t)
		}
	}

	failedCopy := make([]FailedTrack, len(e.failedItems))
	copy(failedCopy, e.failedItems)
	logsCopy := make([]string, len(e.logs))
	copy(logsCopy, e.logs)
	vpnStatusesCopy := make([]vpn.Status, len(e.vpnStatuses))
	copy(vpnStatusesCopy, e.vpnStatuses)

	return StatusSnapshot{
		State:           e.state,
		DestDir:         e.destDir,
		Options:         e.options,
		Total:           e.total,
		Existing:        e.existing,
		Queued:          e.queued,
		Completed:       e.completed,
		Failed:          len(e.failedItems),
		Current:         cur,
		WorkerStates:    workers,
		Tracks:          tracksCopy,
		TracksTruncated: truncated,
		FailedItems:     failedCopy,
		Logs:            logsCopy,
		Alert:           e.alert,
		VPNExitIP:       e.vpnExitIP,
		VPNStatuses:     vpnStatusesCopy,
		CookieCount:     e.cookieCount,
		StartedAt:       e.startedAt,
		FinishedAt:      e.finishedAt,
	}
}

func (e *Engine) broadcastLocked() {
	snap := e.snapshotLocked()
	for ch := range e.subs {
		select {
		case ch <- snap:
		default:
			// Drop stale frame if subscriber is slow
		}
	}
}

func (e *Engine) logf(format string, args ...any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logLocked(format, args...)
}

func (e *Engine) logLocked(format string, args ...any) {
	line := fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
	e.logs = append(e.logs, line)
	if len(e.logs) > 200 {
		e.logs = e.logs[len(e.logs)-200:]
	}
	e.broadcastLocked()
}

func (e *Engine) Start(destDir string, lib model.Library, opts Options) error {
	diff, manifest, err := ComputeDiff(destDir, lib)
	if err != nil {
		return err
	}
	return e.startItems(destDir, diff.Total, diff.Existing, diff.ExistingItems, diff.ToDownload, manifest, opts)
}

func (e *Engine) RetryFailed() error {
	e.mu.Lock()
	if e.state == StateRunning || e.state == StatePaused {
		e.mu.Unlock()
		return errors.New("sync is already active")
	}
	if len(e.failedItems) == 0 || e.destDir == "" {
		e.mu.Unlock()
		return errors.New("no failed tracks to retry")
	}
	destDir := e.destDir
	opts := e.options
	items := make([]model.SyncItem, len(e.failedItems))
	for i, f := range e.failedItems {
		items[i] = f.Item
	}
	e.mu.Unlock()

	manifest, err := LoadManifest(destDir)
	if err != nil {
		return err
	}
	return e.startItems(destDir, len(items), 0, nil, items, manifest, opts)
}

func (e *Engine) startItems(destDir string, total, existing int, existingItems []ExistingTrack, queue []model.SyncItem, manifest *Manifest, opts Options) error {
	opts = opts.Normalized()

	if err := checkDirWritable(destDir); err != nil {
		return err
	}

	dirToScan := e.cookiesDir
	if opts.UseStoredCookies != nil && !*opts.UseStoredCookies {
		dirToScan = ""
	}
	cookiePool, err := LoadCookieSources(dirToScan, opts.CookieFiles, opts.CookiesFromBrowser)
	if err != nil {
		return err
	}

	var activeVPNs []vpn.Slot
	var vpnStatuses []vpn.Status
	var primaryIP string
	if !opts.SkipVPN {
		pool := e.vpnRunner.CheckAll(context.Background())
		allSlots := e.vpnRunner.Slots()
		slotByIface := make(map[string]vpn.Slot, len(allSlots))
		for _, s := range allSlots {
			slotByIface[s.Interface] = s
		}
		for _, st := range pool.Slots {
			if st.Verified {
				if s, ok := slotByIface[st.Interface]; ok {
					activeVPNs = append(activeVPNs, s)
				}
			}
		}
		if len(activeVPNs) == 0 {
			return fmt.Errorf("VPN verification failed: %s", pool.Error)
		}
		vpnStatuses = pool.Slots
		primaryIP = pool.ExitIP
	} else {
		activeVPNs, _ = e.vpnRunner.RefreshSlots(context.Background())
		if len(activeVPNs) == 0 {
			return errors.New("no enabled VPN client interfaces found")
		}
	}

	e.mu.Lock()
	if e.state == StateRunning || e.state == StatePaused {
		e.mu.Unlock()
		return errors.New("a sync job is already running")
	}

	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()

	e.state = StateRunning
	e.destDir = destDir
	e.options = opts
	e.total = total
	e.existing = existing
	e.queued = len(queue)
	e.completed = 0
	e.current = make(map[int]string)
	e.workerStates = make(map[int]WorkerStatus, opts.Workers)
	for w := 1; w <= opts.Workers; w++ {
		e.workerStates[w] = WorkerStatus{ID: w, Phase: "idle"}
	}
	e.tracks = make([]TrackStatus, 0, len(queue)+len(existingItems))
	e.trackIndex = make(map[string]int, len(queue)+len(existingItems))
	for _, item := range queue {
		e.trackIndex[item.Link] = len(e.tracks)
		e.tracks = append(e.tracks, TrackStatus{
			Link:   item.Link,
			Artist: item.Artist,
			Album:  item.Album,
			Track:  item.Track,
			State:  TrackQueued,
		})
	}
	for _, ex := range existingItems {
		e.trackIndex[ex.Item.Link] = len(e.tracks)
		e.tracks = append(e.tracks, TrackStatus{
			Link:     ex.Item.Link,
			Artist:   ex.Item.Artist,
			Album:    ex.Item.Album,
			Track:    ex.Item.Track,
			State:    TrackSkipped,
			Progress: 100,
			Detail:   ex.RelFile,
		})
	}
	e.lastEmit = make(map[int]time.Time)
	e.failedItems = nil
	e.logs = nil
	e.alert = ""
	e.vpnExitIP = primaryIP
	e.vpnStatuses = vpnStatuses
	e.cookieCount = len(cookiePool)
	e.vpnCooldown = make(map[string]time.Time)
	e.vpnFailStreak = make(map[string]int)
	e.botStreak = 0
	e.startedAt = &now
	e.finishedAt = nil
	e.cancelFunc = cancel

	e.logLocked("Starting sync: %d total, %d existing, %d to download (%d workers, %d-%dms jitter)",
		total, existing, len(queue), opts.Workers, opts.MinDelayMs, opts.MaxDelayMs)
	e.logLocked("Active VPN slots (%d): %s", len(activeVPNs), formatVPNLogSummary(activeVPNs, vpnStatuses))
	if len(cookiePool) == 0 {
		e.logLocked("Cookies: none (anonymous mode)")
	} else {
		e.logLocked("Cookies (%d): %s", len(cookiePool), formatCookieLogSummary(cookiePool))
		if len(cookiePool) != len(activeVPNs) {
			e.logLocked("NOTE: %d cookie source(s) vs %d active VPN(s) — matching counts (%d) keeps each Google account pinned to one VPN IP.",
				len(cookiePool), len(activeVPNs), len(activeVPNs))
		}
	}
	e.mu.Unlock()

	go e.runPool(ctx, destDir, queue, manifest, opts, activeVPNs, cookiePool)
	return nil
}

func formatVPNLogSummary(slots []vpn.Slot, statuses []vpn.Status) string {
	ipByIface := make(map[string]string, len(statuses))
	for _, st := range statuses {
		if st.ExitIP != "" {
			ipByIface[st.Interface] = st.ExitIP
		}
	}
	parts := make([]string, 0, len(slots))
	for _, s := range slots {
		if ip := ipByIface[s.Interface]; ip != "" {
			parts = append(parts, fmt.Sprintf("%s=%s", s.Interface, ip))
		} else {
			parts = append(parts, s.Interface)
		}
	}
	return strings.Join(parts, ", ")
}

func formatCookieLogSummary(cookies []CookieSource) string {
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		parts = append(parts, fmt.Sprintf("%s:%s", c.Kind, c.Label))
	}
	return strings.Join(parts, ", ")
}

func (e *Engine) Pause() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == StateRunning {
		e.state = StatePaused
		e.logLocked("Sync paused")
	}
}

func (e *Engine) Resume() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.state == StatePaused {
		e.state = StateRunning
		e.alert = ""
		e.botStreak = 0
		e.vpnCooldown = make(map[string]time.Time)
		e.vpnFailStreak = make(map[string]int)
		e.logLocked("Sync resumed")
		e.pauseCond.Broadcast()
	}
}

func (e *Engine) Cancel() {
	e.mu.Lock()
	if e.state == StateRunning || e.state == StatePaused {
		e.state = StateCanceled
		if e.cancelFunc != nil {
			e.cancelFunc()
		}
		e.pauseCond.Broadcast()
		e.logLocked("Sync canceling...")
	}
	e.mu.Unlock()
}

func (e *Engine) waitIfPaused(ctx context.Context) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for e.state == StatePaused {
		if ctx.Err() != nil {
			return false
		}
		e.pauseCond.Wait()
	}
	return ctx.Err() == nil && e.state == StateRunning
}

const (
	vpnBotCooldown        = 90 * time.Second
	vpnQuarantineStreak   = 3
	vpnQuarantineCooldown = 10 * time.Minute
	maxVPNAttemptsPerItem = 3
)

func (e *Engine) isVPNCooling(iface string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	until, ok := e.vpnCooldown[iface]
	if !ok {
		return false
	}
	if time.Now().After(until) {
		delete(e.vpnCooldown, iface)
		return false
	}
	return true
}

func (e *Engine) markVPNCooldown(iface string, d time.Duration) {
	e.mu.Lock()
	e.vpnCooldown[iface] = time.Now().Add(d)
	e.mu.Unlock()
}

func (e *Engine) recordVPNSuccess(iface string) {
	e.mu.Lock()
	e.vpnFailStreak[iface] = 0
	delete(e.vpnCooldown, iface)
	e.mu.Unlock()
}

func (e *Engine) recordVPNFailure(iface, errMsg string) (streak int, cooldown time.Duration, quarantined bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.vpnFailStreak[iface]++
	streak = e.vpnFailStreak[iface]

	if isRateOrBotError(errMsg) {
		cooldown = vpnBotCooldown
		if streak >= vpnQuarantineStreak {
			cooldown = vpnQuarantineCooldown
			quarantined = true
		}
		e.vpnCooldown[iface] = time.Now().Add(cooldown)
		return streak, cooldown, quarantined
	}

	if streak >= vpnQuarantineStreak {
		cooldown = vpnQuarantineCooldown
		quarantined = true
		e.vpnCooldown[iface] = time.Now().Add(cooldown)
		return streak, cooldown, quarantined
	}

	return streak, 0, false
}

// selectSlotAndCookie picks the VPN slot and cookie source for a track sequence index.
// When cookie count matches active VPN count, each account stays pinned 1-to-1 to one VPN IP.
func selectSlotAndCookie(seq int, activeVPNs []vpn.Slot, cookies []CookieSource, isCooling func(iface string) bool) (vpn.Slot, *CookieSource) {
	if len(activeVPNs) == 0 {
		return vpn.Slot{}, nil
	}
	if seq < 0 {
		seq = -seq
	}
	baseIdx := seq % len(activeVPNs)
	chosenIdx := baseIdx
	if isCooling != nil && isCooling(activeVPNs[baseIdx].Interface) {
		for offset := 1; offset < len(activeVPNs); offset++ {
			cand := (baseIdx + offset) % len(activeVPNs)
			if !isCooling(activeVPNs[cand].Interface) {
				chosenIdx = cand
				break
			}
		}
	}

	var chosenCookie *CookieSource
	if len(cookies) > 0 {
		cookieIdx := seq % len(cookies)
		if len(cookies) == len(activeVPNs) {
			cookieIdx = chosenIdx
		}
		c := cookies[cookieIdx]
		chosenCookie = &c
	}
	return activeVPNs[chosenIdx], chosenCookie
}

func selectNextUntriedSlotAndCookie(seq int, tried map[string]bool, activeVPNs []vpn.Slot, cookies []CookieSource, isCooling func(iface string) bool) (vpn.Slot, *CookieSource, bool) {
	if len(activeVPNs) <= 1 {
		return vpn.Slot{}, nil, false
	}
	if seq < 0 {
		seq = -seq
	}
	baseIdx := seq % len(activeVPNs)
	for offset := 0; offset < len(activeVPNs); offset++ {
		idx := (baseIdx + offset) % len(activeVPNs)
		cand := activeVPNs[idx]
		if tried[cand.Interface] {
			continue
		}
		if isCooling != nil && isCooling(cand.Interface) {
			continue
		}
		var altCookie *CookieSource
		if len(cookies) > 0 {
			cIdx := seq % len(cookies)
			if len(cookies) == len(activeVPNs) {
				cIdx = idx
			}
			c := cookies[cIdx]
			altCookie = &c
		}
		return cand, altCookie, true
	}
	return vpn.Slot{}, nil, false
}

func cookieLabel(c *CookieSource) string {
	if c == nil {
		return "none"
	}
	return c.Label
}

func (e *Engine) runPool(ctx context.Context, destDir string, queue []model.SyncItem, manifest *Manifest, opts Options, activeVPNs []vpn.Slot, cookiePool []CookieSource) {
	if len(queue) == 0 {
		e.mu.Lock()
		now := time.Now()
		e.state = StateCompleted
		e.finishedAt = &now
		e.logLocked("Nothing new to download; library is up to date.")
		e.mu.Unlock()
		return
	}

	if err := os.MkdirAll(destDir, 0o755); err != nil {
		e.mu.Lock()
		now := time.Now()
		e.state = StateCompleted
		e.finishedAt = &now
		e.logLocked("Failed to prepare destination %s: %v", destDir, err)
		e.mu.Unlock()
		return
	}

	tmpRoot := filepath.Join(destDir, ".youtoo-tmp")
	_ = os.MkdirAll(tmpRoot, 0o775)
	_ = os.Chmod(tmpRoot, 0o775)
	if os.Geteuid() == 0 && len(activeVPNs) > 0 && activeVPNs[0].GID > 0 {
		_ = os.Chown(tmpRoot, 0, int(activeVPNs[0].GID))
	}
	defer os.RemoveAll(tmpRoot)

	pauseThreshold := 3
	if len(activeVPNs) > pauseThreshold {
		pauseThreshold = len(activeVPNs)
	}

	var trackSeq atomic.Uint64
	jobs := make(chan model.SyncItem)
	var wg sync.WaitGroup

	for w := 0; w < opts.Workers; w++ {
		workerID := w + 1
		wg.Add(1)
		go func() {
			defer wg.Done()
			rng := rand.New(rand.NewSource(time.Now().UnixNano() + int64(workerID)*7919))
			for item := range jobs {
				if !e.waitIfPaused(ctx) {
					return
				}

				seq := int(trackSeq.Add(1) - 1)
				slot, cookie := selectSlotAndCookie(seq, activeVPNs, cookiePool, e.isVPNCooling)
				cLabel := cookieLabel(cookie)
				label := fmt.Sprintf("%s — %s", item.Artist, item.Track)

				maxAttempts := len(activeVPNs)
				if maxAttempts > maxVPNAttemptsPerItem {
					maxAttempts = maxVPNAttemptsPerItem
				}
				if maxAttempts < 1 {
					maxAttempts = 1
				}

				triedVPNs := make(map[string]bool, maxAttempts)
				var relFile string
				var err error
				for attempt := 0; attempt < maxAttempts; attempt++ {
					e.setWorkerProgress(workerID, item.Link, label, slot.Interface, cLabel, TrackExtracting, 0, "", "", true)
					relFile, err = e.downloadOne(ctx, workerID, destDir, tmpRoot, item, slot, cookie)
					if err == nil {
						e.recordVPNSuccess(slot.Interface)
						break
					}
					if ctx.Err() != nil {
						break
					}

					triedVPNs[slot.Interface] = true
					errMsg := err.Error()
					if isPermanentLocalError(errMsg) {
						break
					}

					streak, cooldown, quarantined := e.recordVPNFailure(slot.Interface, errMsg)
					if quarantined {
						e.logf("VPN-QUARANTINE: %s failed %d times in a row; skipping for %s (last: %s)",
							slot.Interface, streak, cooldown.Round(time.Second), errMsg)
					}

					if attempt+1 >= maxAttempts || len(activeVPNs) <= 1 {
						break
					}

					altSlot, altCookie, ok := selectNextUntriedSlotAndCookie(seq+attempt+1, triedVPNs, activeVPNs, cookiePool, e.isVPNCooling)
					if !ok {
						break
					}
					altLabel := cookieLabel(altCookie)
					retryDelay := time.Duration(1000+rng.Intn(1000)) * time.Millisecond
					if isRateOrBotError(errMsg) {
						retryDelay = time.Duration(3000+rng.Intn(2000)) * time.Millisecond
					}
					e.setWorkerIdlePhase(workerID, fmt.Sprintf("failover to %s", altSlot.Interface))
					e.logf("FAILOVER-RETRY [%s] %s (%s) -> %s (%s) after %s (%s)",
						item.Link, slot.Interface, cLabel, altSlot.Interface, altLabel, retryDelay.Round(time.Millisecond), errMsg)

					select {
					case <-ctx.Done():
						return
					case <-time.After(retryDelay):
					}

					if !e.waitIfPaused(ctx) {
						return
					}
					slot = altSlot
					cookie = altCookie
					cLabel = altLabel
				}

				e.mu.Lock()
				delete(e.current, workerID)
				if err != nil {
					if ctx.Err() == nil {
						e.setTrackStateLocked(item.Link, slot.Interface, cLabel, TrackFailed, 0, err.Error(), workerID)
						e.failedItems = append(e.failedItems, FailedTrack{Item: item, Error: err.Error()})
						e.logLocked("FAIL [%s] (%s | %s) %s — %s: %v", item.Link, slot.Interface, cLabel, item.Artist, item.Track, err)
						if isRateOrBotError(err.Error()) {
							e.botStreak++
							if e.botStreak >= pauseThreshold {
								e.state = StatePaused
								e.alert = "YouTube returned consecutive bot/rate-limit errors across VPN slots. Rotate Surfshark endpoints or refresh cookies, then Resume."
								e.logLocked("AUTO-PAUSED: %s", e.alert)
							}
						}
					} else {
						e.setTrackStateLocked(item.Link, slot.Interface, cLabel, TrackQueued, 0, "canceled", 0)
					}
				} else {
					e.botStreak = 0
					e.completed++
					_ = manifest.Record(item, relFile)
					e.setTrackStateLocked(item.Link, slot.Interface, cLabel, TrackCompleted, 100, relFile, 0)
					e.logLocked("OK [%s] (%s | %s) -> %s", item.Link, slot.Interface, cLabel, relFile)
				}
				e.workerStates[workerID] = WorkerStatus{ID: workerID, Phase: "idle"}
				e.broadcastLocked()
				e.mu.Unlock()

				if isRateOrBotErrorMsg(err) && ctx.Err() == nil {
					backoff := time.Duration(30+rng.Intn(30)) * time.Second
					e.setWorkerIdlePhase(workerID, fmt.Sprintf("backoff (%s)", backoff.Round(time.Second)))
					e.logf("Rate-limit backoff %s on worker %d", backoff.Round(time.Second), workerID)
					select {
					case <-ctx.Done():
						return
					case <-time.After(backoff):
					}
					e.setWorkerIdlePhase(workerID, "idle")
				} else if ctx.Err() == nil {
					jitterMs := opts.MinDelayMs
					if opts.MaxDelayMs > opts.MinDelayMs {
						jitterMs += rng.Intn(opts.MaxDelayMs - opts.MinDelayMs + 1)
					}
					e.setWorkerIdlePhase(workerID, fmt.Sprintf("waiting (%.1fs)", float64(jitterMs)/1000.0))
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Duration(jitterMs) * time.Millisecond):
					}
					e.setWorkerIdlePhase(workerID, "idle")
				}
			}
		}()
	}

feedLoop:
	for _, item := range queue {
		if !e.waitIfPaused(ctx) {
			break feedLoop
		}
		select {
		case jobs <- item:
		case <-ctx.Done():
			break feedLoop
		}
	}
	close(jobs)
	wg.Wait()

	e.mu.Lock()
	now := time.Now()
	e.finishedAt = &now
	for id := range e.workerStates {
		e.workerStates[id] = WorkerStatus{ID: id, Phase: "idle"}
	}
	if e.state == StateCanceled || ctx.Err() != nil {
		e.state = StateCanceled
		e.logLocked("Sync canceled.")
	} else {
		e.state = StateCompleted
		e.logLocked("Sync finished: %d downloaded, %d failed.", e.completed, len(e.failedItems))
	}
	e.mu.Unlock()
}

var (
	ytdlpAnonClientProfiles = []string{"", "android_vr", "tv_simply"}
	ytdlpAuthClientProfiles = []string{"", "web_safari", "tv"}
)

func hasWarmJSCache(slotCacheDir string) bool {
	entries, err := os.ReadDir(filepath.Join(slotCacheDir, "youtube-sigfuncs"))
	return err == nil && len(entries) > 0
}

func (e *Engine) setTrackStateLocked(link, vpnIface, cookieLbl string, state TrackState, progress float64, detail string, workerID int) {
	idx, ok := e.trackIndex[link]
	if !ok || idx < 0 || idx >= len(e.tracks) {
		return
	}
	if vpnIface != "" {
		e.tracks[idx].VPN = vpnIface
	}
	if cookieLbl != "" {
		e.tracks[idx].Cookie = cookieLbl
	}
	e.tracks[idx].State = state
	e.tracks[idx].Progress = progress
	e.tracks[idx].Detail = detail
	e.tracks[idx].WorkerID = workerID
}

func (e *Engine) setWorkerIdlePhase(workerID int, phase string) {
	e.mu.Lock()
	e.workerStates[workerID] = WorkerStatus{ID: workerID, Phase: phase}
	e.broadcastLocked()
	e.mu.Unlock()
}

func (e *Engine) setWorkerProgress(workerID int, link, trackLabel, vpnIface, cookieLbl string, state TrackState, pct float64, speed, eta string, force bool) {
	e.mu.Lock()
	defer e.mu.Unlock()

	prev := e.workerStates[workerID]
	now := time.Now()
	if !force && prev.Phase == string(state) && now.Sub(e.lastEmit[workerID]) < 250*time.Millisecond {
		return
	}
	e.lastEmit[workerID] = now

	e.current[workerID] = trackLabel
	e.workerStates[workerID] = WorkerStatus{
		ID:      workerID,
		Track:   trackLabel,
		Link:    link,
		VPN:     vpnIface,
		Cookie:  cookieLbl,
		Phase:   string(state),
		Percent: pct,
		Speed:   speed,
		ETA:     eta,
	}

	detail := ""
	switch state {
	case TrackDownloading:
		if speed != "" && eta != "" {
			detail = speed + " · ETA " + eta
		} else if speed != "" {
			detail = speed
		}
	case TrackExtracting:
		detail = "extracting stream"
	case TrackPostprocessing:
		detail = "muxing & cover art"
	case TrackTagging:
		detail = "writing metadata"
	}
	e.setTrackStateLocked(link, vpnIface, cookieLbl, state, pct, detail, workerID)
	e.broadcastLocked()
}

func parseYtdlpProgressLine(line string) (phase TrackState, pct float64, speed, eta string, matched bool) {
	if strings.HasPrefix(line, "YOUTOO_PROG|") {
		parts := strings.Split(line, "|")
		if len(parts) >= 6 {
			dl, _ := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
			tot, _ := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
			if tot <= 0 {
				tot, _ = strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
			}
			if tot > 0 && dl >= 0 {
				pct = (dl / tot) * 100
				if pct > 100 {
					pct = 100
				}
			}
			speed = cleanProgressField(parts[4])
			eta = cleanProgressField(parts[5])
			return TrackDownloading, pct, speed, eta, true
		}
	}
	if strings.HasPrefix(line, "[ExtractAudio]") || strings.HasPrefix(line, "[Metadata]") || strings.HasPrefix(line, "[EmbedThumbnail]") || strings.HasPrefix(line, "[FixupM4a]") {
		return TrackPostprocessing, 100, "", "", true
	}
	if strings.HasPrefix(line, "[download] Destination:") {
		return TrackDownloading, 0, "", "", true
	}
	return "", 0, "", "", false
}

func cleanProgressField(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || s == "NA" || s == "N/A" || strings.HasPrefix(s, "Unknown") {
		return ""
	}
	return s
}

func buildYtdlpArgs(cacheDir, ffmpegLoc, outTmpl, client, watchURL string, cookie *CookieSource, stagedCookiePath string, embedThumb bool) []string {
	args := []string{
		"--no-config",
		"--no-playlist",
	}
	if cookie == nil {
		args = append(args, "--no-cookies")
	} else if cookie.Kind == CookieKindFile {
		args = append(args, "--cookies", stagedCookiePath)
	} else if cookie.Kind == CookieKindBrowser {
		args = append(args, "--cookies-from-browser", cookie.Value)
	}

	args = append(args,
		"--cache-dir", cacheDir,
		"--newline",
		"--progress",
		"--progress-template", "download:YOUTOO_PROG|%(progress.downloaded_bytes)s|%(progress.total_bytes)s|%(progress.total_bytes_estimate)s|%(progress._speed_str)s|%(progress._eta_str)s",
		"--socket-timeout", "20",
		"--retries", "2",
		"--ffmpeg-location", ffmpegLoc,
		"-f", "bestaudio[ext=m4a]/bestaudio/best",
		"-x",
		"--audio-format", "best",
		"--embed-metadata",
	)
	if embedThumb {
		args = append(args, "--embed-thumbnail", "--convert-thumbnails", "jpg")
	}
	args = append(args,
		"--postprocessor-args", "ffmpeg:-threads 1",
		"-o", outTmpl,
	)
	if client != "" {
		args = append(args, "--extractor-args", "youtube:player_client="+client)
	}
	args = append(args, watchURL)
	return args
}

func cleanStageTrackFiles(stageDir string) {
	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Name() == "cookies.txt" {
			continue
		}
		_ = os.RemoveAll(filepath.Join(stageDir, entry.Name()))
	}
}

func stageCookieFile(srcPath, stageDir string, slot vpn.Slot) (string, error) {
	data, err := os.ReadFile(srcPath)
	if err != nil {
		return "", fmt.Errorf("read cookie file %s: %w", srcPath, err)
	}
	dstPath := filepath.Join(stageDir, "cookies.txt")
	if err := os.WriteFile(dstPath, data, 0o600); err != nil {
		return "", fmt.Errorf("stage cookie file: %w", err)
	}
	if os.Geteuid() == 0 && slot.UID > 0 {
		_ = os.Chown(dstPath, int(slot.UID), int(slot.GID))
	}
	return dstPath, nil
}

func (e *Engine) downloadOne(ctx context.Context, workerID int, destDir, tmpRoot string, item model.SyncItem, slot vpn.Slot, cookie *CookieSource) (string, error) {
	stageDir := filepath.Join(tmpRoot, item.Link)
	_ = os.RemoveAll(stageDir)
	if err := os.MkdirAll(stageDir, 0o770); err != nil {
		return "", err
	}
	_ = os.Chmod(stageDir, 0o770)
	if os.Geteuid() == 0 && slot.UID > 0 {
		_ = os.Chown(stageDir, int(slot.UID), int(slot.GID))
	}
	defer os.RemoveAll(stageDir)

	slotCacheDir := filepath.Join(e.cacheDir, slot.Interface)
	_ = os.MkdirAll(e.cacheDir, 0o775)
	_ = os.MkdirAll(slotCacheDir, 0o750)
	if os.Geteuid() == 0 && slot.UID > 0 {
		_ = os.Chown(e.cacheDir, 0, int(slot.GID))
		_ = os.Chown(slotCacheDir, int(slot.UID), int(slot.GID))
	}

	var stagedCookiePath string
	if cookie != nil && cookie.Kind == CookieKindFile {
		var err error
		stagedCookiePath, err = stageCookieFile(cookie.Value, stageDir, slot)
		if err != nil {
			return "", err
		}
	}

	// Prevent multiple workers from spawning concurrent QuickJS base.js AST solves on a cold cache.
	if !hasWarmJSCache(slotCacheDir) {
		e.coldCacheMu.Lock()
		defer e.coldCacheMu.Unlock()
	}

	profiles := ytdlpAnonClientProfiles
	if cookie != nil {
		profiles = ytdlpAuthClientProfiles
	}

	cLabel := cookieLabel(cookie)
	label := fmt.Sprintf("%s — %s", item.Artist, item.Track)
	var firstErr error
	for i, client := range profiles {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		e.setWorkerProgress(workerID, item.Link, label, slot.Interface, cLabel, TrackExtracting, 0, "", "", true)
		stagedFile, err := e.runYtdlp(ctx, workerID, label, stageDir, slotCacheDir, item, client, slot, cookie, stagedCookiePath, true)
		if err != nil && ctx.Err() == nil && isEmbedThumbnailError(err.Error()) {
			e.logf("RETRY-NO-THUMB [%s] (%s) thumbnail embed failed; retrying without cover art", item.Link, slot.Interface)
			cleanStageTrackFiles(stageDir)
			e.setWorkerProgress(workerID, item.Link, label, slot.Interface, cLabel, TrackExtracting, 0, "", "", true)
			stagedFile, err = e.runYtdlp(ctx, workerID, label, stageDir, slotCacheDir, item, client, slot, cookie, stagedCookiePath, false)
		}
		if err == nil {
			e.setWorkerProgress(workerID, item.Link, label, slot.Interface, cLabel, TrackTagging, 100, "", "", true)
			return e.finalizeFile(ctx, destDir, stageDir, stagedFile, item)
		}
		if i == 0 {
			firstErr = err
		}
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "video unavailable") ||
			strings.Contains(low, "this video is not available") ||
			strings.Contains(low, "not available in your country") ||
			strings.Contains(low, "private video") ||
			strings.Contains(low, "has been removed") ||
			strings.Contains(low, "copyright") ||
			strings.Contains(low, "permission denied") ||
			strings.Contains(low, "postprocessing") {
			return "", err
		}
	}
	return "", firstErr
}

func (e *Engine) runYtdlp(ctx context.Context, workerID int, label, stageDir, slotCacheDir string, item model.SyncItem, client string, slot vpn.Slot, cookie *CookieSource, stagedCookiePath string, embedThumb bool) (string, error) {
	outTmpl := "track.%(ext)s"
	ffmpegLoc := e.ffmpegBin
	if filepath.IsAbs(ffmpegLoc) {
		ffmpegLoc = filepath.Dir(ffmpegLoc)
	}
	args := buildYtdlpArgs(slotCacheDir, ffmpegLoc, outTmpl, client, item.WatchURL(), cookie, stagedCookiePath, embedThumb)

	dlCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	cmd, err := e.vpnRunner.CommandFor(dlCtx, slot, e.ytdlpBin, args...)
	if err != nil {
		return "", err
	}
	cmd.Dir = stageDir
	cmd.WaitDelay = 3 * time.Second
	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}

	if err := cmd.Start(); err != nil {
		return "", err
	}

	cLabel := cookieLabel(cookie)
	var stderrLines []string
	var errMu sync.Mutex
	var pipeWG sync.WaitGroup
	pipeWG.Add(2)

	readStream := func(r io.Reader, captureErr bool) {
		defer pipeWG.Done()
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if captureErr {
				errMu.Lock()
				stderrLines = append(stderrLines, line)
				if len(stderrLines) > 50 {
					stderrLines = stderrLines[len(stderrLines)-50:]
				}
				errMu.Unlock()
			}
			if phase, pct, speed, eta, ok := parseYtdlpProgressLine(line); ok {
				force := phase != TrackDownloading
				e.setWorkerProgress(workerID, item.Link, label, slot.Interface, cLabel, phase, pct, speed, eta, force)
			}
		}
	}

	go readStream(stdoutPipe, false)
	go readStream(stderrPipe, true)
	pipeWG.Wait()

	if err := cmd.Wait(); err != nil {
		errMu.Lock()
		msg := strings.TrimSpace(strings.Join(stderrLines, "\n"))
		errMu.Unlock()
		if msg == "" {
			msg = err.Error()
		}
		lines := strings.Split(msg, "\n")
		return "", errors.New(lines[len(lines)-1])
	}

	entries, err := os.ReadDir(stageDir)
	if err != nil {
		return "", err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		ext := strings.ToLower(filepath.Ext(name))
		for _, allowed := range knownAudioExts {
			if ext == allowed {
				return filepath.Join(stageDir, name), nil
			}
		}
	}
	return "", errors.New("yt-dlp finished but produced no audio file")
}

func (e *Engine) finalizeFile(ctx context.Context, destDir, stageDir, stagedFile string, item model.SyncItem) (string, error) {
	ext := strings.ToLower(filepath.Ext(stagedFile))
	relFile := item.RelBase() + ext
	targetPath := filepath.Join(destDir, relFile)

	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return "", err
	}

	// Apply clean Artist/Album/Title tags with zero re-encoding.
	taggedFile := filepath.Join(stageDir, "tagged"+ext)
	ffCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ffCmd := exec.CommandContext(ffCtx, e.ffmpegBin,
		"-y", "-v", "error",
		"-threads", "1",
		"-i", stagedFile,
		"-map", "0",
		"-c", "copy",
		"-metadata", "title="+item.Track,
		"-metadata", "artist="+item.Artist,
		"-metadata", "album="+item.Album,
		"-metadata", "album_artist="+item.Artist,
		taggedFile,
	)
	finalSource := stagedFile
	if err := ffCmd.Run(); err == nil {
		if info, statErr := os.Stat(taggedFile); statErr == nil && info.Size() > 0 {
			finalSource = taggedFile
		}
	}

	// Copy/rename atomically across potential filesystem boundaries
	if err := moveFile(finalSource, targetPath); err != nil {
		return "", err
	}
	_ = os.Chmod(targetPath, 0o644)
	return relFile, nil
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	tmpDst := dst + ".part"
	out, err := os.OpenFile(tmpDst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmpDst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmpDst)
		return err
	}
	if err := os.Rename(tmpDst, dst); err != nil {
		_ = os.Remove(tmpDst)
		return err
	}
	_ = os.Remove(src)
	return nil
}

func checkDirWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("destination %s not writable: %w", dir, err)
	}
	f, err := os.CreateTemp(dir, ".youtoo-writecheck-*")
	if err != nil {
		return fmt.Errorf("destination %s not writable: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return nil
}

func isEmbedThumbnailError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "unable to embed") ||
		strings.Contains(low, "embedthumbnail") ||
		(strings.Contains(low, "postprocessing") && strings.Contains(low, "embed"))
}

func isPermanentLocalError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "private video") ||
		strings.Contains(low, "has been removed") ||
		strings.Contains(low, "copyright") ||
		strings.Contains(low, "members-only") ||
		strings.Contains(low, "join this channel") ||
		strings.Contains(low, "permission denied") ||
		strings.Contains(low, "no space left on device") ||
		strings.Contains(low, "read-only file system") ||
		strings.Contains(low, "postprocessing")
}

func isRateOrBotError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "429") ||
		strings.Contains(low, "too many requests") ||
		strings.Contains(low, "not a bot") ||
		strings.Contains(low, "confirm you") ||
		strings.Contains(low, "http error 403")
}

func isRateOrBotErrorMsg(err error) bool {
	if err == nil {
		return false
	}
	return isRateOrBotError(err.Error())
}
