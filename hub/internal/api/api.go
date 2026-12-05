package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/Asmodeus8/gridnest/hub/internal/config"
	"github.com/Asmodeus8/gridnest/hub/internal/hub"
	"github.com/Asmodeus8/gridnest/hub/internal/store"
)

type Server struct {
	cfg     *config.Config
	hub     *hub.Hub
	store   *store.Store
	web     fs.FS
	fwDir   string
	version string
}

func New(cfg *config.Config, h *hub.Hub, st *store.Store, web fs.FS, fwDir, version string) *Server {
	return &Server{cfg: cfg, hub: h, store: st, web: web, fwDir: fwDir, version: version}
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "version": s.version})
	})
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/stream", s.stream)
	mux.HandleFunc("GET /api/history", s.history)
	mux.HandleFunc("GET /api/energy", s.energy)
	mux.HandleFunc("GET /api/sources", s.sources)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/loads/{id}/override", s.override)
	mux.HandleFunc("DELETE /api/loads/{id}/override", s.clearOverride)
	mux.HandleFunc("PUT /api/firmware/{name}", s.uploadFirmware)
	mux.HandleFunc("POST /api/nodes/{id}/ota", s.ota)
	mux.Handle("GET /fw/", http.StripPrefix("/fw/", http.FileServer(http.Dir(s.fwDir))))
	mux.Handle("GET /", http.FileServerFS(s.web))
	return s.guard(mux)
}

func (s *Server) guard(next http.Handler) http.Handler {
	if s.cfg.HTTPUser == "" {
		return next
	}
	user, pass := []byte(s.cfg.HTTPUser), []byte(s.cfg.HTTPPass)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || len(r.URL.Path) > 4 && r.URL.Path[:4] == "/fw/" {
			next.ServeHTTP(w, r)
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || subtle.ConstantTimeCompare([]byte(u), user) != 1 || subtle.ConstantTimeCompare([]byte(p), pass) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="gridnest"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.hub.State())
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		fail(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, cancel := s.hub.Subscribe()
	defer cancel()
	first, _ := json.Marshal(s.hub.State())
	fmt.Fprintf(w, "data: %s\n\n", first)
	flusher.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg := <-ch:
			fmt.Fprintf(w, "data: %s\n\n", msg)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func intParam(r *http.Request, name string, def, min, max int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	hours := intParam(r, "hours", 24, 1, 24*31)
	bucket := time.Duration(intParam(r, "bucket", max(60, hours*60*60/288), 60, 86400)) * time.Second
	since := time.Now().Add(-time.Duration(hours) * time.Hour)
	pts, err := s.store.Series(r.Context(), since, bucket)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"bucket": int(bucket.Seconds()), "points": pts})
}

func (s *Server) energy(w http.ResponseWriter, r *http.Request) {
	days := intParam(r, "days", 7, 1, 366)
	now := time.Now().In(s.cfg.Location)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, s.cfg.Location).AddDate(0, 0, -(days - 1))
	rows, err := s.store.Energy(r.Context(), start, s.cfg.Location)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": start.Format("2006-01-02"), "days": days, "rows": rows})
}

func (s *Server) sources(w http.ResponseWriter, r *http.Request) {
	hours := intParam(r, "hours", 24, 1, 24*31)
	now := time.Now()
	segs, err := s.store.Sources(r.Context(), now.Add(-time.Duration(hours)*time.Hour), now)
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"segments": segs})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	ev, err := s.store.Events(r.Context(), intParam(r, "limit", 50, 1, 500))
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": ev})
}

func (s *Server) override(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On      bool `json:"on"`
		Minutes int  `json:"minutes"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
		fail(w, http.StatusBadRequest, "invalid body")
		return
	}
	if body.Minutes <= 0 || body.Minutes > 24*60 {
		fail(w, http.StatusBadRequest, "minutes must be 1-1440")
		return
	}
	if err := s.hub.SetOverride(r.PathValue("id"), body.On, time.Duration(body.Minutes)*time.Minute); err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.hub.State())
}

func (s *Server) clearOverride(w http.ResponseWriter, r *http.Request) {
	if err := s.hub.ClearOverride(r.PathValue("id")); err != nil {
		fail(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.hub.State())
}

var fwName = regexp.MustCompile(`^[a-zA-Z0-9._-]{1,64}\.bin$`)

const maxFirmware = 4 << 20

func (s *Server) uploadFirmware(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !fwName.MatchString(name) {
		fail(w, http.StatusBadRequest, "name must end in .bin")
		return
	}
	if err := os.MkdirAll(s.fwDir, 0o755); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	tmp, err := os.CreateTemp(s.fwDir, ".upload-*")
	if err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(r.Body, maxFirmware+1))
	tmp.Close()
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if n > maxFirmware {
		fail(w, http.StatusRequestEntityTooLarge, "firmware larger than 4 MiB")
		return
	}
	head := make([]byte, 1)
	f, _ := os.Open(tmp.Name())
	f.Read(head)
	f.Close()
	if n < 1024 || head[0] != 0xE9 {
		fail(w, http.StatusBadRequest, "not an ESP32 app image")
		return
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.fwDir, name)); err != nil {
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "size": n, "sha256": hex.EncodeToString(hash.Sum(nil))})
}

func (s *Server) ota(w http.ResponseWriter, r *http.Request) {
	var body struct {
		File string `json:"file"`
		Base string `json:"base"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil || !fwName.MatchString(body.File) {
		fail(w, http.StatusBadRequest, "file is required")
		return
	}
	path := filepath.Join(s.fwDir, body.File)
	f, err := os.Open(path)
	if err != nil {
		fail(w, http.StatusNotFound, "firmware not uploaded")
		return
	}
	hash := sha256.New()
	io.Copy(hash, f)
	f.Close()
	base := body.Base
	if base == "" {
		base = "http://" + r.Host
	}
	url := base + "/fw/" + body.File
	if err := s.hub.SendOTA(r.PathValue("id"), url, hex.EncodeToString(hash.Sum(nil))); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fail(w, http.StatusNotFound, err.Error())
			return
		}
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"url": url})
}
