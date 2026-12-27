package syncer

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"youtoo/internal/model"
)

const (
	CookieKindFile    = "file"
	CookieKindBrowser = "browser"
)

type CookieSource struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
	Value string `json:"value"`
}

type CookieFileInfo struct {
	Name           string    `json:"name"`
	Size           int64     `json:"size"`
	CookieCount    int       `json:"cookieCount"`
	HasYouTubeAuth bool      `json:"hasYouTubeAuth"`
	ModifiedAt     time.Time `json:"modifiedAt"`
}

var allowedBrowsers = map[string]struct{}{
	"brave":    {},
	"chrome":   {},
	"chromium": {},
	"edge":     {},
	"firefox":  {},
	"opera":    {},
	"safari":   {},
	"vivaldi":  {},
	"whale":    {},
}

var ytAuthCookieNames = map[string]struct{}{
	"SID":            {},
	"HSID":           {},
	"SSID":           {},
	"APISID":         {},
	"SAPISID":        {},
	"__Secure-1PSID": {},
	"__Secure-3PSID": {},
	"LOGIN_INFO":     {},
}

// ValidateBrowserCookieSpec validates yt-dlp's BROWSER[+KEYRING][:PROFILE][::CONTAINER] format.
func ValidateBrowserCookieSpec(spec string) error {
	s := strings.TrimSpace(spec)
	if s == "" {
		return errors.New("empty browser cookie spec")
	}
	if strings.ContainsAny(s, "\r\n\x00") {
		return errors.New("browser cookie spec contains invalid control characters")
	}
	if strings.HasPrefix(s, "-") {
		return fmt.Errorf("invalid browser cookie spec %q", s)
	}

	cut := len(s)
	if idx := strings.IndexByte(s, '+'); idx >= 0 && idx < cut {
		cut = idx
	}
	if idx := strings.IndexByte(s, ':'); idx >= 0 && idx < cut {
		cut = idx
	}
	browser := strings.ToLower(strings.TrimSpace(s[:cut]))
	if _, ok := allowedBrowsers[browser]; !ok {
		return fmt.Errorf("unsupported browser %q in %q (allowed: brave, chrome, chromium, edge, firefox, opera, safari, vivaldi, whale)", browser, s)
	}
	return nil
}

// ValidateNetscapeCookies parses a Netscape HTTP Cookie File and checks YouTube/Google auth presence.
func ValidateNetscapeCookies(data []byte) (cookieCount int, hasYouTubeAuth bool, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return 0, false, errors.New("cookie file is empty")
	}

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		isHTTPOnly := strings.HasPrefix(trimmed, "#HttpOnly_")
		if strings.HasPrefix(trimmed, "#") && !isHTTPOnly {
			continue
		}

		parseLine := line
		if isHTTPOnly {
			parseLine = strings.TrimPrefix(trimmed, "#HttpOnly_")
		}
		fields := strings.Split(parseLine, "\t")
		if len(fields) != 7 {
			continue
		}
		domain := strings.TrimSpace(fields[0])
		name := strings.TrimSpace(fields[5])
		if domain == "" || name == "" {
			continue
		}

		cookieCount++
		lowDomain := strings.ToLower(domain)
		if strings.Contains(lowDomain, "youtube.com") || strings.Contains(lowDomain, "google.com") {
			if _, ok := ytAuthCookieNames[name]; ok {
				hasYouTubeAuth = true
			}
		}
	}
	if scanErr := scanner.Err(); scanErr != nil {
		return 0, false, fmt.Errorf("scan cookie file: %w", scanErr)
	}
	if cookieCount == 0 {
		return 0, false, errors.New("no valid Netscape cookie entries found")
	}
	return cookieCount, hasYouTubeAuth, nil
}

func sanitizeCookieFileName(origName string) (string, error) {
	normalized := strings.ReplaceAll(strings.TrimSpace(origName), "\\", "/")
	base := filepath.Base(normalized)
	if base == "" || base == "." || base == ".." || base == "/" {
		base = "cookies"
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	cleanStem := model.SanitizeSegment(stem)
	if cleanStem == "" {
		cleanStem = "cookies"
	}
	return cleanStem + ".txt", nil
}

func ListCookieFiles(dir string) ([]CookieFileInfo, error) {
	if strings.TrimSpace(dir) == "" {
		return []CookieFileInfo{}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []CookieFileInfo{}, nil
		}
		return nil, err
	}

	files := make([]CookieFileInfo, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if strings.ToLower(filepath.Ext(entry.Name())) != ".txt" {
			continue
		}
		fullPath := filepath.Join(dir, entry.Name())
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(fullPath)
		if err != nil {
			continue
		}
		count, hasAuth, parseErr := ValidateNetscapeCookies(data)
		if parseErr != nil {
			continue
		}
		files = append(files, CookieFileInfo{
			Name:           entry.Name(),
			Size:           info.Size(),
			CookieCount:    count,
			HasYouTubeAuth: hasAuth,
			ModifiedAt:     info.ModTime().UTC(),
		})
	}
	sort.Slice(files, func(i, j int) bool {
		return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
	})
	return files, nil
}

func SaveCookieFile(dir, origName string, data []byte) (CookieFileInfo, error) {
	if strings.TrimSpace(dir) == "" {
		return CookieFileInfo{}, errors.New("cookies directory is not configured")
	}
	count, hasAuth, err := ValidateNetscapeCookies(data)
	if err != nil {
		return CookieFileInfo{}, err
	}
	name, err := sanitizeCookieFileName(origName)
	if err != nil {
		return CookieFileInfo{}, err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return CookieFileInfo{}, err
	}

	dst := filepath.Join(dir, name)
	tmp, err := os.CreateTemp(dir, ".cookie-tmp-*")
	if err != nil {
		return CookieFileInfo{}, err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return CookieFileInfo{}, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return CookieFileInfo{}, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return CookieFileInfo{}, err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		_ = os.Remove(tmpName)
		return CookieFileInfo{}, err
	}

	info, err := os.Stat(dst)
	if err != nil {
		return CookieFileInfo{}, err
	}
	return CookieFileInfo{
		Name:           name,
		Size:           info.Size(),
		CookieCount:    count,
		HasYouTubeAuth: hasAuth,
		ModifiedAt:     info.ModTime().UTC(),
	}, nil
}

func DeleteCookieFile(dir, name string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("cookies directory is not configured")
	}
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." || strings.HasPrefix(name, ".") {
		return errors.New("invalid cookie filename")
	}
	if filepath.Base(name) != name || strings.ToLower(filepath.Ext(name)) != ".txt" {
		return errors.New("invalid cookie filename")
	}
	cleanDir := filepath.Clean(dir)
	target := filepath.Join(cleanDir, name)
	if filepath.Dir(target) != cleanDir {
		return errors.New("invalid cookie path")
	}
	if err := os.Remove(target); err != nil {
		return err
	}
	return nil
}

// LoadCookieSources merges stored Netscape files, extra CLI files, and validated browser specs.
func LoadCookieSources(cookiesDir string, extraFiles []string, browserSpecs []string) ([]CookieSource, error) {
	var sources []CookieSource
	seen := make(map[string]struct{})
	addSource := func(src CookieSource) {
		key := src.Kind + "|" + src.Value
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		sources = append(sources, src)
	}

	if strings.TrimSpace(cookiesDir) != "" {
		files, err := ListCookieFiles(cookiesDir)
		if err != nil {
			return nil, fmt.Errorf("list cookies in %s: %w", cookiesDir, err)
		}
		for _, f := range files {
			addSource(CookieSource{
				Kind:  CookieKindFile,
				Label: f.Name,
				Value: filepath.Join(cookiesDir, f.Name),
			})
		}
	}

	for _, rawPath := range extraFiles {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read cookie file %s: %w", p, err)
		}
		if _, _, err := ValidateNetscapeCookies(data); err != nil {
			return nil, fmt.Errorf("invalid cookie file %s: %w", p, err)
		}
		addSource(CookieSource{
			Kind:  CookieKindFile,
			Label: filepath.Base(p),
			Value: p,
		})
	}

	for _, rawSpec := range browserSpecs {
		spec := strings.TrimSpace(rawSpec)
		if spec == "" {
			continue
		}
		if err := ValidateBrowserCookieSpec(spec); err != nil {
			return nil, err
		}
		addSource(CookieSource{
			Kind:  CookieKindBrowser,
			Label: spec,
			Value: spec,
		})
	}

	return sources, nil
}
