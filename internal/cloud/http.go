package cloud

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"fileshare/internal/objstore"
	"fileshare/internal/protocol"
	"fileshare/internal/reading"
	"fileshare/internal/web"
)

const maxJSONBody = 32 << 20

func NewHandler(svc *Service, token string) http.Handler {
	h := &handler{svc: svc}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/push", h.push)
	mux.HandleFunc("GET /v1/changes", h.changes)
	mux.HandleFunc("POST /v1/blobs/missing", h.missing)
	mux.HandleFunc("PUT /v1/blobs/{hash}", h.putBlob)
	mux.HandleFunc("GET /v1/blobs/{hash}", h.getBlob)
	mux.HandleFunc("GET /v1/events", h.events)
	mux.HandleFunc("GET /v1/files", h.listFiles)
	mux.HandleFunc("GET /files/{path...}", h.rawFile)
	mux.HandleFunc("GET /v1/positions", h.listPositions)
	mux.HandleFunc("GET /v1/positions/{path...}", h.getPosition)
	mux.HandleFunc("PUT /v1/positions/{path...}", h.putPosition)
	mux.HandleFunc("POST /v1/positions/{path...}", h.putPosition)
	mux.HandleFunc("GET /view/{path...}", h.viewer)
	mux.Handle("GET /static/", http.StripPrefix("/static/", staticHandler()))
	mux.HandleFunc("GET /{$}", h.index)
	return auth(token, mux)
}

type handler struct {
	svc *Service
}

func auth(token string, next http.Handler) http.Handler {
	if token == "" {
		return next
	}
	ok := func(got string) bool {
		return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ok(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")) {
			next.ServeHTTP(w, r)
			return
		}
		if c, err := r.Cookie("gosync_token"); err == nil && ok(c.Value) {
			next.ServeHTTP(w, r)
			return
		}
		if q := r.URL.Query().Get("token"); ok(q) {
			http.SetCookie(w, &http.Cookie{Name: "gosync_token", Value: q, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600})
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, maxJSONBody)).Decode(v)
}

func (h *handler) push(w http.ResponseWriter, r *http.Request) {
	var req protocol.PushRequest
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	resp, err := h.svc.Push(r.Context(), req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, resp)
}

func (h *handler) changes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	since, _ := strconv.ParseUint(q.Get("since"), 10, 64)
	limit, _ := strconv.Atoi(q.Get("limit"))
	resp, err := h.svc.Pull(r.Context(), since, limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, resp)
}

func (h *handler) missing(w http.ResponseWriter, r *http.Request) {
	var req protocol.MissingRequest
	if err := readJSON(r, &req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	missing, err := h.svc.Missing(r.Context(), req.Hashes)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, protocol.MissingResponse{Missing: missing})
}

func (h *handler) putBlob(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	if !objstore.ValidHash(hash) {
		http.Error(w, "bad hash", http.StatusBadRequest)
		return
	}
	err := h.svc.blobs.Put(r.Context(), hash, r.Body)
	if errors.Is(err, objstore.ErrHashMismatch) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) getBlob(w http.ResponseWriter, r *http.Request) {
	hash := r.PathValue("hash")
	h.serveBlob(w, r, hash, hash, time.Time{})
}

func (h *handler) serveBlob(w http.ResponseWriter, r *http.Request, hash, name string, mod time.Time) {
	if !objstore.ValidHash(hash) {
		http.Error(w, "bad hash", http.StatusBadRequest)
		return
	}
	rc, err := h.svc.blobs.Open(r.Context(), hash)
	if errors.Is(err, objstore.ErrNotFound) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	w.Header().Set("ETag", `"`+hash+`"`)
	if rs, ok := rc.(io.ReadSeeker); ok {
		http.ServeContent(w, r, name, mod, rs)
		return
	}
	if ct := mime.TypeByExtension(path.Ext(name)); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	io.Copy(w, rc)
}

func (h *handler) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	ch := h.svc.hub.Subscribe()
	defer h.svc.hub.Unsubscribe(ch)
	head, err := h.svc.store.Head(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	fmt.Fprintf(w, "event: head\ndata: %d\n\n", head)
	flusher.Flush()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.Name, ev.Data)
			flusher.Flush()
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			flusher.Flush()
		}
	}
}

func (h *handler) listFiles(w http.ResponseWriter, r *http.Request) {
	files, err := h.svc.Files(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if files == nil {
		files = []protocol.FileVersion{}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	writeJSON(w, files)
}

func (h *handler) rawFile(w http.ResponseWriter, r *http.Request) {
	p := r.PathValue("path")
	fv, ok, err := h.svc.store.Get(r.Context(), p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok || fv.Deleted {
		http.NotFound(w, r)
		return
	}
	h.serveBlob(w, r, fv.Hash, path.Base(p), time.Time{})
}

func staticHandler() http.Handler {
	fsrv := http.FileServerFS(web.Static())
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "pdfjs/") {
			w.Header().Set("Cache-Control", "public, max-age=604800")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		fsrv.ServeHTTP(w, r)
	})
}

func (h *handler) index(w http.ResponseWriter, r *http.Request) {
	files, err := h.svc.Files(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	progress := map[string]*web.Progress{}
	if positions, err := h.svc.ListPositions(r.Context()); err == nil {
		for _, p := range positions {
			progress[p.Path] = &web.Progress{Page: p.Page, Pages: p.Pages, Device: p.Device, When: time.UnixMilli(p.Clock.Wall)}
		}
	}
	items := make([]web.Item, 0, len(files))
	for _, f := range files {
		items = append(items, web.Item{Path: f.Path, Size: f.Size, Progress: progress[f.Path]})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	web.RenderIndex(w, items)
}

func (h *handler) viewer(w http.ResponseWriter, r *http.Request) {
	page, err := web.Viewer()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Write(page)
}

func (h *handler) listPositions(w http.ResponseWriter, r *http.Request) {
	positions, err := h.svc.ListPositions(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if positions == nil {
		positions = []reading.Position{}
	}
	writeJSON(w, positions)
}

func (h *handler) getPosition(w http.ResponseWriter, r *http.Request) {
	pos, ok, err := h.svc.GetPosition(r.Context(), r.PathValue("path"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, pos)
}

func (h *handler) putPosition(w http.ResponseWriter, r *http.Request) {
	var upd reading.Update
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&upd); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	upd.Path = r.PathValue("path")
	res, err := h.svc.UpdatePosition(r.Context(), upd)
	var bad *BadRequestError
	if errors.As(err, &bad) {
		http.Error(w, bad.Error(), http.StatusBadRequest)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, res)
}
