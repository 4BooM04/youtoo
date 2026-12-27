package model

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
)

// Library matches the JSON schema exported by the YouToo Chrome extension.
type Library struct {
	Artists []Artist `json:"artists"`
}

type Artist struct {
	Name   string  `json:"name"`
	Albums []Album `json:"albums"`
}

type Album struct {
	Album  string  `json:"album"`
	Tracks []Track `json:"tracks"`
}

type Track struct {
	Name string `json:"name"`
	Link string `json:"link"`
}

type SyncItem struct {
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Track  string `json:"track"`
	Link   string `json:"link"`
}

var videoIDRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
var videoIDInURLRegex = regexp.MustCompile(`(?:[?&]v=|youtu\.be/)([A-Za-z0-9_-]{11})`)

// ExtractVideoID validates a bare 11-char YouTube video ID or extracts one from a YouTube URL.
func ExtractVideoID(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if videoIDRegex.MatchString(s) {
		return s, true
	}
	if m := videoIDInURLRegex.FindStringSubmatch(s); len(m) == 2 {
		return m[1], true
	}
	return "", false
}

// Flatten validates and deduplicates tracks by video ID, preserving Artist/Album/Track hierarchy.
func (l *Library) Flatten() ([]SyncItem, int) {
	seen := make(map[string]struct{})
	items := make([]SyncItem, 0)
	invalidCount := 0

	for _, artist := range l.Artists {
		artistName := fallbackName(artist.Name, "Unknown Artist")
		for _, album := range artist.Albums {
			albumName := fallbackName(album.Album, "Singles")
			for _, track := range album.Tracks {
				id, ok := ExtractVideoID(track.Link)
				if !ok {
					invalidCount++
					continue
				}
				if _, dup := seen[id]; dup {
					continue
				}
				seen[id] = struct{}{}
				trackName := fallbackName(track.Name, id)
				items = append(items, SyncItem{
					Artist: artistName,
					Album:  albumName,
					Track:  trackName,
					Link:   id,
				})
			}
		}
	}
	return items, invalidCount
}

func fallbackName(v, def string) string {
	t := strings.TrimSpace(v)
	if t == "" {
		return def
	}
	return t
}

// SanitizeSegment cleans a single path component for safe ext4/SMB/macOS filenames.
func SanitizeSegment(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range strings.TrimSpace(name) {
		if unicode.IsControl(r) {
			continue
		}
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(b.String(), ". ")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		cleaned = "Unknown"
	}
	// Trim cleanly on rune boundaries to stay well under filesystem component limits.
	if len(cleaned) > 120 {
		runes := []rune(cleaned)
		for len(string(runes)) > 120 {
			runes = runes[:len(runes)-1]
		}
		cleaned = strings.TrimRight(string(runes), ". ")
		if cleaned == "" {
			cleaned = "Unknown"
		}
	}
	return cleaned
}

// RelBase returns the relative path Artist/Album/Track without file extension.
func (s SyncItem) RelBase() string {
	return filepath.Join(
		SanitizeSegment(s.Artist),
		SanitizeSegment(s.Album),
		SanitizeSegment(s.Track),
	)
}

func (s SyncItem) WatchURL() string {
	return fmt.Sprintf("https://music.youtube.com/watch?v=%s", s.Link)
}
