package web

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"youtoo/internal/syncer"
	"youtoo/internal/vpn"
)

func TestServerFSAndPathTraversal(t *testing.T) {
	root := t.TempDir()
	cookiesDir := t.TempDir()
	sub := filepath.Join(root, "Download", "music")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "Music"), 0o755); err != nil {
		t.Fatal(err)
	}

	runner := vpn.NewRunner(vpn.Config{Interface: "wgclient1"})
	engine := syncer.NewEngine(runner, "yt-dlp", "ffmpeg", t.TempDir(), cookiesDir)
	srv := NewServer(root, cookiesDir, runner, engine)

	// Traversal attempt must fail
	req := httptest.NewRequest(http.MethodGet, "/api/fs?path=/etc", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on outside path, got %d", rec.Code)
	}

	// Valid root listing
	req = httptest.NewRequest(http.MethodGet, "/api/fs", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on root list, got %d", rec.Code)
	}
	var fsResp struct {
		DefaultDest string `json:"defaultDest"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &fsResp); err != nil {
		t.Fatalf("decode /api/fs: %v", err)
	}
	if fsResp.DefaultDest != sub {
		t.Fatalf("expected defaultDest %q, got %q", sub, fsResp.DefaultDest)
	}

	// Create folder
	body, _ := json.Marshal(map[string]string{"parent": root, "name": "New/Album"})
	req = httptest.NewRequest(http.MethodPost, "/api/fs/mkdir", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on mkdir, got %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(root, "New_Album")); err != nil {
		t.Fatalf("expected sanitized folder New_Album to exist: %v", err)
	}
}

func TestServerCookieEndpoints(t *testing.T) {
	root := t.TempDir()
	cookiesDir := t.TempDir()
	runner := vpn.NewRunner(vpn.Config{Interface: "wgclient1"})
	engine := syncer.NewEngine(runner, "yt-dlp", "ffmpeg", t.TempDir(), cookiesDir)
	srv := NewServer(root, cookiesDir, runner, engine)

	// 1. Invalid JSON cookie upload must return 400
	badBody, _ := json.Marshal(map[string]string{"name": "bad.txt", "content": "invalid"})
	req := httptest.NewRequest(http.MethodPost, "/api/cookies", bytes.NewReader(badBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid cookie content, got %d", rec.Code)
	}

	// 2. Valid multipart upload
	validCookies := "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t1893456000\tSAPISID\tabc123\n"
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "acc1.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(validCookies))
	_ = mw.Close()

	req = httptest.NewRequest(http.MethodPost, "/api/cookies", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid multipart upload, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. List cookies
	req = httptest.NewRequest(http.MethodGet, "/api/cookies", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on list, got %d", rec.Code)
	}
	var listResp struct {
		Files []syncer.CookieFileInfo `json:"files"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Files) != 1 || listResp.Files[0].Name != "acc1.txt" || !listResp.Files[0].HasYouTubeAuth {
		t.Fatalf("unexpected cookie list: %+v", listResp.Files)
	}

	// 4. Delete cookie
	req = httptest.NewRequest(http.MethodDelete, "/api/cookies/acc1.txt", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on delete, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Delete missing cookie returns 404
	req = httptest.NewRequest(http.MethodDelete, "/api/cookies/acc1.txt", nil)
	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on missing delete, got %d", rec.Code)
	}
}
