package web

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"youtoo/internal/model"
	"youtoo/internal/syncer"
	"youtoo/internal/vpn"
)

//go:embed static/*
var staticFiles embed.FS

type Server struct {
	fsRoot     string
	cookiesDir string
	vpnRunner  *vpn.Runner
	engine     *syncer.Engine
	mux        *http.ServeMux
}

func NewServer(fsRoot, cookiesDir string, runner *vpn.Runner, engine *syncer.Engine) *Server {
	absRoot, err := filepath.Abs(fsRoot)
	if err != nil {
		absRoot = fsRoot
	}
	s := &Server{
		fsRoot:     filepath.Clean(absRoot),
		cookiesDir: cookiesDir,
		vpnRunner:  runner,
		engine:     engine,
		mux:        http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) routes() {
	sub, _ := fs.Sub(staticFiles, "static")
	fileServer := http.FileServer(http.FS(sub))

	s.mux.HandleFunc("GET /api/vpn", s.handleVPN)
	s.mux.HandleFunc("GET /api/cookies", s.handleCookiesList)
	s.mux.HandleFunc("POST /api/cookies", s.handleCookiesUpload)
	s.mux.HandleFunc("DELETE /api/cookies/{name}", s.handleCookiesDelete)
	s.mux.HandleFunc("GET /api/fs", s.handleFSList)
	s.mux.HandleFunc("POST /api/fs/mkdir", s.handleFSMkdir)
	s.mux.HandleFunc("POST /api/diff", s.handleDiff)
	s.mux.HandleFunc("POST /api/sync/start", s.handleSyncStart)
	s.mux.HandleFunc("POST /api/sync/pause", s.handleSyncPause)
	s.mux.HandleFunc("POST /api/sync/resume", s.handleSyncResume)
	s.mux.HandleFunc("POST /api/sync/cancel", s.handleSyncCancel)
	s.mux.HandleFunc("POST /api/sync/retry-failed", s.handleRetryFailed)
	s.mux.HandleFunc("GET /api/sync/status", s.handleSyncStatus)
	s.mux.HandleFunc("GET /api/sync/events", s.handleSyncEvents)
	s.mux.Handle("GET /", fileServer)
}

func (s *Server) resolveSafePath(requested string) (string, error) {
	if strings.TrimSpace(requested) == "" {
		return s.fsRoot, nil
	}
	cleaned := filepath.Clean(requested)
	if !filepath.IsAbs(cleaned) {
		cleaned = filepath.Join(s.fsRoot, cleaned)
	}
	if cleaned != s.fsRoot && !strings.HasPrefix(cleaned, s.fsRoot+string(filepath.Separator)) {
		return "", errors.New("path is outside allowed drive root")
	}
	return cleaned, nil
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) handleVPN(w http.ResponseWriter, r *http.Request) {
	pool := s.vpnRunner.CheckAll(r.Context())
	writeJSON(w, http.StatusOK, pool)
}

func (s *Server) handleCookiesList(w http.ResponseWriter, _ *http.Request) {
	files, err := syncer.ListCookieFiles(s.cookiesDir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"cookiesDir": s.cookiesDir,
		"files":      files,
	})
}

func (s *Server) handleCookiesUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	ct := strings.ToLower(r.Header.Get("Content-Type"))

	var saved []syncer.CookieFileInfo
	if strings.HasPrefix(ct, "multipart/form-data") {
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		defer func() {
			if r.MultipartForm != nil {
				_ = r.MultipartForm.RemoveAll()
			}
		}()

		fileHeaders := append(r.MultipartForm.File["file"], r.MultipartForm.File["files"]...)
		if len(fileHeaders) == 0 {
			writeErr(w, http.StatusBadRequest, errors.New("missing multipart form field 'file' or 'files'"))
			return
		}
		for _, fh := range fileHeaders {
			f, err := fh.Open()
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			data, readErr := io.ReadAll(io.LimitReader(f, 4<<20))
			_ = f.Close()
			if readErr != nil {
				writeErr(w, http.StatusBadRequest, readErr)
				return
			}
			info, err := syncer.SaveCookieFile(s.cookiesDir, fh.Filename, data)
			if err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
			saved = append(saved, info)
		}
	} else {
		var body struct {
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		info, err := syncer.SaveCookieFile(s.cookiesDir, body.Name, []byte(body.Content))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		saved = append(saved, info)
	}

	files, err := syncer.ListCookieFiles(s.cookiesDir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"saved": saved,
		"files": files,
	})
}

func (s *Server) handleCookiesDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := syncer.DeleteCookieFile(s.cookiesDir, name); err != nil {
		if os.IsNotExist(err) {
			writeErr(w, http.StatusNotFound, err)
			return
		}
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	files, err := syncer.ListCookieFiles(s.cookiesDir)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"files": files,
	})
}

type dirEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (s *Server) handleFSList(w http.ResponseWriter, r *http.Request) {
	target, err := s.resolveSafePath(r.URL.Query().Get("path"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	dirs := make([]dirEntry, 0)
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		dirs = append(dirs, dirEntry{
			Name: entry.Name(),
			Path: filepath.Join(target, entry.Name()),
		})
	}
	sort.Slice(dirs, func(i, j int) bool {
		return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
	})

	parent := ""
	if target != s.fsRoot {
		parent = filepath.Dir(target)
	}

	defaultDest := ""
	for _, candidate := range []string{
		filepath.Join(s.fsRoot, "Download", "music"),
		filepath.Join(s.fsRoot, "Music"),
	} {
		if isDirWritable(candidate) {
			defaultDest = candidate
			break
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"root":        s.fsRoot,
		"current":     target,
		"parent":      parent,
		"writable":    isDirWritable(target),
		"defaultDest": defaultDest,
		"dirs":        dirs,
	})
}

func isDirWritable(dir string) bool {
	f, err := os.CreateTemp(dir, ".youtoo-perm-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	parent, err := s.resolveSafePath(body.Parent)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	name := model.SanitizeSegment(body.Name)
	if name == "" || name == "Unknown" && strings.TrimSpace(body.Name) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("invalid folder name"))
		return
	}
	target := filepath.Join(parent, name)
	if err := os.MkdirAll(target, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": target})
}

type syncPayload struct {
	DestDir string         `json:"destDir"`
	Library model.Library  `json:"library"`
	Options syncer.Options `json:"options"`
}

func (s *Server) handleDiff(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	var body syncPayload
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	destDir, err := s.resolveSafePath(body.DestDir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	diff, _, err := syncer.ComputeDiff(destDir, body.Library)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	preview := diff.ToDownload
	if len(preview) > 20 {
		preview = preview[:20]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"destDir":    destDir,
		"total":      diff.Total,
		"invalid":    diff.Invalid,
		"existing":   diff.Existing,
		"toDownload": len(diff.ToDownload),
		"preview":    preview,
	})
}

func (s *Server) handleSyncStart(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	var body syncPayload
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	destDir, err := s.resolveSafePath(body.DestDir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.engine.Start(destDir, body.Library, body.Options); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleSyncPause(w http.ResponseWriter, _ *http.Request) {
	s.engine.Pause()
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleSyncResume(w http.ResponseWriter, _ *http.Request) {
	s.engine.Resume()
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleSyncCancel(w http.ResponseWriter, _ *http.Request) {
	s.engine.Cancel()
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleRetryFailed(w http.ResponseWriter, _ *http.Request) {
	if err := s.engine.RetryFailed(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleSyncStatus(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.engine.Snapshot())
}

func (s *Server) handleSyncEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := s.engine.Subscribe()
	defer s.engine.Unsubscribe(ch)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.engine.Closed():
			return
		case snap, open := <-ch:
			if !open {
				return
			}
			data, err := json.Marshal(snap)
			if err != nil {
				continue
			}
			_, _ = w.Write([]byte("data: "))
			_, _ = w.Write(data)
			_, _ = w.Write([]byte("\n\n"))
			flusher.Flush()
		}
	}
}
