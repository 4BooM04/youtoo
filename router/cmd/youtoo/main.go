package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"youtoo/internal/model"
	"youtoo/internal/syncer"
	"youtoo/internal/vpn"
	"youtoo/internal/web"
)

const defaultVPNSlots = "auto"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	sub := os.Args[1]
	switch sub {
	case "serve":
		runServe(os.Args[2:])
	case "sync":
		runSync(os.Args[2:])
	case "check-vpn":
		runCheckVPN(os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `youtoo - YouTube Music library sync tool

Usage:
  youtoo serve [flags]      Start the LAN Web UI and download server
  youtoo sync [flags]       Run a one-shot CLI sync from library.json
  youtoo check-vpn [flags]  Verify active VPN client interfaces and exit IPs
`)
}

type commonFlags struct {
	vpnSlots           *string
	vpnAuto            *bool
	vpnIface           *string
	vpnUID             *uint
	vpnGID             *uint
	ytdlpBin           *string
	ffmpegBin          *string
	cacheDir           *string
	cookiesDir         *string
	cookies            *string
	cookiesFromBrowser *string
}

func addCommonFlags(fs *flag.FlagSet) *commonFlags {
	return &commonFlags{
		vpnSlots:           fs.String("vpn-slots", defaultVPNSlots, "VPN slots: 'auto' to dynamically use all enabled VPN clients, or comma-separated iface:uid:gid"),
		vpnAuto:            fs.Bool("vpn-auto", false, "Dynamically discover and use all enabled VPN clients (same as --vpn-slots=auto)"),
		vpnIface:           fs.String("vpn-iface", "wgclient1", "Legacy single WireGuard interface name"),
		vpnUID:             fs.Uint("vpn-uid", 225, "Base UID (auto mode) or legacy single UID pinned to VPN routing table"),
		vpnGID:             fs.Uint("vpn-gid", 225, "GID pinned to VPN routing table"),
		ytdlpBin:           fs.String("ytdlp", "yt-dlp", "Path to yt-dlp binary"),
		ffmpegBin:          fs.String("ffmpeg", "ffmpeg", "Path to ffmpeg binary"),
		cacheDir:           fs.String("cache-dir", "/usr/local/share/youtoo-cache", "Persistent yt-dlp cache directory"),
		cookiesDir:         fs.String("cookies-dir", "/usr/local/share/youtoo-cookies", "Directory holding Netscape cookies*.txt files for rotation"),
		cookies:            fs.String("cookies", "", "Comma-separated Netscape cookie file paths"),
		cookiesFromBrowser: fs.String("cookies-from-browser", "", "Comma-separated yt-dlp --cookies-from-browser specs (e.g. chrome:Default,chrome:Profile 1)"),
	}
}

func buildVPNConfig(fs *flag.FlagSet, cf *commonFlags) (vpn.Config, error) {
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if *cf.vpnAuto || (!visited["vpn-iface"] && strings.EqualFold(strings.TrimSpace(*cf.vpnSlots), "auto")) {
		return vpn.Config{
			Auto:    true,
			BaseUID: uint32(*cf.vpnUID),
			GID:     uint32(*cf.vpnGID),
		}, nil
	}

	if !visited["vpn-slots"] && (visited["vpn-iface"] || visited["vpn-uid"] || visited["vpn-gid"]) {
		return vpn.Config{
			Interface: *cf.vpnIface,
			UID:       uint32(*cf.vpnUID),
			GID:       uint32(*cf.vpnGID),
		}, nil
	}

	slots, err := vpn.ParseSlots(*cf.vpnSlots)
	if err != nil {
		return vpn.Config{}, err
	}
	return vpn.Config{Slots: slots}, nil
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func runServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "192.168.8.1:9093", "HTTP listen address")
	root := fs.String("root", "/tmp/mountd/disk1_part1", "Allowed storage root path")
	cf := addCommonFlags(fs)
	_ = fs.Parse(args)

	vpnCfg, err := buildVPNConfig(fs, cf)
	if err != nil {
		log.Fatalf("invalid VPN configuration: %v", err)
	}
	runner := vpn.NewRunner(vpnCfg)
	engine := syncer.NewEngine(runner, *cf.ytdlpBin, *cf.ffmpegBin, *cf.cacheDir, *cf.cookiesDir)
	srv := web.NewServer(*root, *cf.cookiesDir, runner, engine)

	httpServer := &http.Server{
		Addr:              *listen,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
		<-sigCh
		engine.Cancel()
		engine.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(ctx)
	}()

	initialSlots, _ := runner.RefreshSlots(context.Background())
	slotNames := make([]string, 0, len(initialSlots))
	for _, s := range initialSlots {
		slotNames = append(slotNames, fmt.Sprintf("%s(uid=%d)", s.Interface, s.UID))
	}
	vpnDesc := strings.Join(slotNames, ", ")
	if runner.Auto() {
		if vpnDesc == "" {
			vpnDesc = "auto: none currently enabled"
		} else {
			vpnDesc = "auto: " + vpnDesc
		}
	}
	log.Printf("youtoo Web UI listening on http://%s (root=%s, cookies=%s, vpns=[%s])",
		*listen, *root, *cf.cookiesDir, vpnDesc)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("server error: %v", err)
	}
}

func runSync(args []string) {
	fs := flag.NewFlagSet("sync", flag.ExitOnError)
	filePath := fs.String("file", "", "Path to library.json")
	destDir := fs.String("dest", "/tmp/mountd/disk1_part1/Download/music", "Destination folder on drive")
	workers := fs.Int("workers", 1, "Concurrent download workers (1-4)")
	minDelay := fs.Int("min-delay-ms", 2000, "Minimum jitter delay between tracks (ms)")
	maxDelay := fs.Int("max-delay-ms", 5000, "Maximum jitter delay between tracks (ms)")
	skipVPN := fs.Bool("skip-vpn-check", false, "Skip wgclient exit IP verification")
	cf := addCommonFlags(fs)
	_ = fs.Parse(args)

	if *filePath == "" || *destDir == "" {
		log.Fatal("--file and --dest are required")
	}

	vpnCfg, err := buildVPNConfig(fs, cf)
	if err != nil {
		log.Fatalf("invalid VPN configuration: %v", err)
	}

	raw, err := os.ReadFile(*filePath)
	if err != nil {
		log.Fatalf("read library: %v", err)
	}
	var lib model.Library
	if err := json.Unmarshal(raw, &lib); err != nil {
		log.Fatalf("parse library: %v", err)
	}

	runner := vpn.NewRunner(vpnCfg)
	engine := syncer.NewEngine(runner, *cf.ytdlpBin, *cf.ffmpegBin, *cf.cacheDir, *cf.cookiesDir)
	ch := engine.Subscribe()
	defer engine.Unsubscribe(ch)

	err = engine.Start(*destDir, lib, syncer.Options{
		Workers:            *workers,
		MinDelayMs:         *minDelay,
		MaxDelayMs:         *maxDelay,
		SkipVPN:            *skipVPN,
		CookieFiles:        splitCSV(*cf.cookies),
		CookiesFromBrowser: splitCSV(*cf.cookiesFromBrowser),
	})
	if err != nil {
		log.Fatalf("start failed: %v", err)
	}

	printed := 0
	for snap := range ch {
		for printed < len(snap.Logs) {
			fmt.Println(snap.Logs[printed])
			printed++
		}
		if snap.State == syncer.StateCompleted || snap.State == syncer.StateCanceled {
			if snap.Failed > 0 {
				os.Exit(1)
			}
			return
		}
	}
}

func runCheckVPN(args []string) {
	fs := flag.NewFlagSet("check-vpn", flag.ExitOnError)
	requireAll := fs.Bool("require-all", false, "Exit non-zero unless every configured VPN slot is verified")
	cf := addCommonFlags(fs)
	_ = fs.Parse(args)

	vpnCfg, err := buildVPNConfig(fs, cf)
	if err != nil {
		log.Fatalf("invalid VPN configuration: %v", err)
	}

	runner := vpn.NewRunner(vpnCfg)
	pool := runner.CheckAll(context.Background())
	out, _ := json.MarshalIndent(pool, "", "  ")
	fmt.Println(string(out))
	if pool.VerifiedCount == 0 || (*requireAll && pool.VerifiedCount < pool.TotalCount) {
		os.Exit(1)
	}
}
