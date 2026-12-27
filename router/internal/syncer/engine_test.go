package syncer

import (
	"math"
	"slices"
	"testing"

	"youtoo/internal/vpn"
)

func TestParseYtdlpProgressLine(t *testing.T) {
	phase, pct, speed, eta, ok := parseYtdlpProgressLine("YOUTOO_PROG|1048576|2097152|NA| 2.50MiB/s|00:01")
	if !ok || phase != TrackDownloading {
		t.Fatalf("expected downloading phase, got ok=%v phase=%q", ok, phase)
	}
	if math.Abs(pct-50.0) > 0.01 {
		t.Fatalf("expected 50%%, got %.2f", pct)
	}
	if speed != "2.50MiB/s" || eta != "00:01" {
		t.Fatalf("unexpected speed/eta: %q / %q", speed, eta)
	}

	phase, pct, _, _, ok = parseYtdlpProgressLine("[EmbedThumbnail] ffmpeg: Adding thumbnail to \"track.m4a\"")
	if !ok || phase != TrackPostprocessing || pct != 100 {
		t.Fatalf("expected postprocessing 100%%, got ok=%v phase=%q pct=%.1f", ok, phase, pct)
	}
}

func TestSelectSlotAndCookieRotation(t *testing.T) {
	vpns := []vpn.Slot{
		{Interface: "wgclient1", UID: 225, GID: 225},
		{Interface: "wgclient2", UID: 226, GID: 225},
		{Interface: "wgclient3", UID: 227, GID: 225},
		{Interface: "wgclient4", UID: 228, GID: 225},
	}
	cookies4 := []CookieSource{
		{Kind: CookieKindFile, Label: "c1.txt", Value: "/tmp/c1.txt"},
		{Kind: CookieKindFile, Label: "c2.txt", Value: "/tmp/c2.txt"},
		{Kind: CookieKindFile, Label: "c3.txt", Value: "/tmp/c3.txt"},
		{Kind: CookieKindFile, Label: "c4.txt", Value: "/tmp/c4.txt"},
	}

	// 4 VPNs + 4 cookies -> 1-to-1 consistent pairing rotating every track
	for seq := 0; seq < 8; seq++ {
		slot, cookie := selectSlotAndCookie(seq, vpns, cookies4, nil)
		wantIdx := seq % 4
		if slot.Interface != vpns[wantIdx].Interface {
			t.Fatalf("seq %d: got slot %s, want %s", seq, slot.Interface, vpns[wantIdx].Interface)
		}
		if cookie == nil || cookie.Label != cookies4[wantIdx].Label {
			t.Fatalf("seq %d: got cookie %+v, want %s", seq, cookie, cookies4[wantIdx].Label)
		}
	}

	// Cooldown on wgclient2 skips to wgclient3 AND selects c3.txt to preserve 1-to-1 pinning
	slot, cookie := selectSlotAndCookie(1, vpns, cookies4, func(iface string) bool {
		return iface == "wgclient2"
	})
	if slot.Interface != "wgclient3" || cookie == nil || cookie.Label != "c3.txt" {
		t.Fatalf("cooldown skip mismatch: got (%s, %+v), want (wgclient3, c3.txt)", slot.Interface, cookie)
	}

	// Failover selects a different untried VPN and matching cookie
	tried := map[string]bool{"wgclient1": true}
	retrySlot, retryCookie, ok := selectNextUntriedSlotAndCookie(1, tried, vpns, cookies4, nil)
	if !ok || retrySlot.Interface != "wgclient2" || retryCookie == nil || retryCookie.Label != "c2.txt" {
		t.Fatalf("failover mismatch: got ok=%v (%s, %+v), want (wgclient2, c2.txt)", ok, retrySlot.Interface, retryCookie)
	}

	// Failover skips both tried and quarantined/cooling VPNs
	tried["wgclient2"] = true
	retrySlot, retryCookie, ok = selectNextUntriedSlotAndCookie(2, tried, vpns, cookies4, func(iface string) bool {
		return iface == "wgclient4"
	})
	if !ok || retrySlot.Interface != "wgclient3" || retryCookie == nil || retryCookie.Label != "c3.txt" {
		t.Fatalf("failover skip mismatch: got ok=%v (%s, %+v), want (wgclient3, c3.txt)", ok, retrySlot.Interface, retryCookie)
	}

	// When all remaining untried VPNs are quarantined/cooling, failover returns ok=false
	tried["wgclient3"] = true
	_, _, ok = selectNextUntriedSlotAndCookie(3, tried, vpns, cookies4, func(iface string) bool {
		return iface == "wgclient4"
	})
	if ok {
		t.Fatalf("expected ok=false when only remaining VPN is cooling")
	}

	// 4 VPNs + 2 cookies -> both VPN and cookie rotate every track
	cookies2 := cookies4[:2]
	s0, c0 := selectSlotAndCookie(0, vpns, cookies2, nil)
	s1, c1 := selectSlotAndCookie(1, vpns, cookies2, nil)
	s2, c2 := selectSlotAndCookie(2, vpns, cookies2, nil)
	if s0.Interface != "wgclient1" || c0.Label != "c1.txt" ||
		s1.Interface != "wgclient2" || c1.Label != "c2.txt" ||
		s2.Interface != "wgclient3" || c2.Label != "c1.txt" {
		t.Fatalf("4-vpn 2-cookie rotation mismatch: (%s,%s) (%s,%s) (%s,%s)",
			s0.Interface, c0.Label, s1.Interface, c1.Label, s2.Interface, c2.Label)
	}

	// 0 cookies -> anonymous rotation
	anonSlot, anonCookie := selectSlotAndCookie(3, vpns, nil, nil)
	if anonSlot.Interface != "wgclient4" || anonCookie != nil {
		t.Fatalf("anonymous rotation mismatch: got (%s, %+v)", anonSlot.Interface, anonCookie)
	}
}

func TestBuildYtdlpArgsCookieFlags(t *testing.T) {
	// 1. Anonymous (with cover art)
	anonArgs := buildYtdlpArgs("/cache", "/usr/bin", "track.%(ext)s", "", "https://music.youtube.com/watch?v=CC4yJ-pcaLY", nil, "", true)
	if !slices.Contains(anonArgs, "--no-cookies") {
		t.Fatalf("expected --no-cookies in anonymous args: %v", anonArgs)
	}
	if slices.Contains(anonArgs, "--cookies") || slices.Contains(anonArgs, "--cookies-from-browser") {
		t.Fatalf("unexpected cookie flags in anonymous args: %v", anonArgs)
	}
	if !slices.Contains(anonArgs, "--embed-thumbnail") || !slices.Contains(anonArgs, "--convert-thumbnails") {
		t.Fatalf("expected thumbnail embed + jpg conversion flags: %v", anonArgs)
	}

	// 2. Cookie file (without cover art fallback)
	fileCookie := &CookieSource{Kind: CookieKindFile, Label: "c1.txt", Value: "/etc/c1.txt"}
	fileArgs := buildYtdlpArgs("/cache", "/usr/bin", "track.%(ext)s", "web_safari", "https://music.youtube.com/watch?v=CC4yJ-pcaLY", fileCookie, "/stage/cookies.txt", false)
	if slices.Contains(fileArgs, "--no-cookies") || slices.Contains(fileArgs, "--cookies-from-browser") {
		t.Fatalf("unexpected conflicting cookie flags in file args: %v", fileArgs)
	}
	if slices.Contains(fileArgs, "--embed-thumbnail") || slices.Contains(fileArgs, "--convert-thumbnails") {
		t.Fatalf("unexpected thumbnail flags when embedThumb=false: %v", fileArgs)
	}
	idx := slices.Index(fileArgs, "--cookies")
	if idx < 0 || idx+1 >= len(fileArgs) || fileArgs[idx+1] != "/stage/cookies.txt" {
		t.Fatalf("expected --cookies /stage/cookies.txt in args: %v", fileArgs)
	}

	// 3. Browser cookie
	browserCookie := &CookieSource{Kind: CookieKindBrowser, Label: "chrome:Profile 1", Value: "chrome:Profile 1"}
	browserArgs := buildYtdlpArgs("/cache", "/usr/bin", "track.%(ext)s", "tv", "https://music.youtube.com/watch?v=CC4yJ-pcaLY", browserCookie, "", true)
	if slices.Contains(browserArgs, "--no-cookies") || slices.Contains(browserArgs, "--cookies") {
		t.Fatalf("unexpected conflicting cookie flags in browser args: %v", browserArgs)
	}
	bIdx := slices.Index(browserArgs, "--cookies-from-browser")
	if bIdx < 0 || bIdx+1 >= len(browserArgs) || browserArgs[bIdx+1] != "chrome:Profile 1" {
		t.Fatalf("expected --cookies-from-browser chrome:Profile 1 in args: %v", browserArgs)
	}

	// 4. Embed thumbnail error detection
	if !isEmbedThumbnailError("ERROR: Postprocessing: Unable to embed using ffprobe & ffmpeg;   Stream #1:0 -> #0:1 (copy)") {
		t.Fatalf("expected isEmbedThumbnailError=true for ffprobe/ffmpeg embed failure")
	}
	if isEmbedThumbnailError("ERROR: [youtube] nOVEbtOHzTI: This video is not available") {
		t.Fatalf("expected isEmbedThumbnailError=false for video unavailable")
	}
}

func TestVPNQuarantineAndErrorClassification(t *testing.T) {
	eng := NewEngine(nil, "yt-dlp", "ffmpeg", t.TempDir(), "")

	if isPermanentLocalError("ERROR: [youtube] nOVEbtOHzTI: This video is not available") {
		t.Fatalf("geo/VPN unavailable error should trigger VPN failover, not permanent abort")
	}
	if isPermanentLocalError("ERROR: [youtube] 8S-JgbXkhAI: Video unavailable. This video is not available") {
		t.Fatalf("video unavailable error should trigger VPN failover, not permanent abort")
	}
	if isPermanentLocalError("ERROR: [download] Got error: HTTP Error 503: Service Unavailable. Giving up after 2 retries") {
		t.Fatalf("HTTP 503 should trigger VPN failover, not permanent abort")
	}
	if !isPermanentLocalError("ERROR: [youtube] abcdef12345: Private video") {
		t.Fatalf("private video should be treated as permanent")
	}
	if !isPermanentLocalError("Permission denied") {
		t.Fatalf("permission denied should be treated as permanent")
	}

	// 1st and 2nd failures on wgclient4 do not quarantine yet
	for i := 1; i <= 2; i++ {
		streak, cd, quarantined := eng.recordVPNFailure("wgclient4", "ERROR: [youtube] x: This video is not available")
		if streak != i || cd != 0 || quarantined {
			t.Fatalf("fail %d: got streak=%d cd=%v quarantined=%v", i, streak, cd, quarantined)
		}
		if eng.isVPNCooling("wgclient4") {
			t.Fatalf("wgclient4 should not be cooling after %d failures", i)
		}
	}

	// 3rd consecutive failure quarantines wgclient4
	streak, cd, quarantined := eng.recordVPNFailure("wgclient4", "ERROR: [youtube] x: This video is not available")
	if streak != 3 || cd != vpnQuarantineCooldown || !quarantined {
		t.Fatalf("fail 3: got streak=%d cd=%v quarantined=%v", streak, cd, quarantined)
	}
	if !eng.isVPNCooling("wgclient4") {
		t.Fatalf("wgclient4 should be cooling after 3 consecutive failures")
	}

	// Success resets streak and clears cooldown
	eng.recordVPNSuccess("wgclient4")
	if eng.isVPNCooling("wgclient4") {
		t.Fatalf("wgclient4 cooldown should clear after success")
	}
	streak, _, quarantined = eng.recordVPNFailure("wgclient4", "ERROR: [youtube] x: This video is not available")
	if streak != 1 || quarantined {
		t.Fatalf("expected streak reset to 1, got %d (quarantined=%v)", streak, quarantined)
	}
}
