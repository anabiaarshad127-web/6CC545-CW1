package app

// Week 7: one authoritative file store per node. The store owns file content
// and committed metadata; the CW1 catalogue (used by GET /v1/files and the
// gRPC ListFiles service) is rebuilt from the store's snapshot inside the
// commit flow, so REST and gRPC always describe the same committed files.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"example.edu/6cc545/cw1/internal/events"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/state"
	"example.edu/6cc545/cw1/internal/storage"
	"example.edu/6cc545/cw1/internal/syncstate"
)

type fileService struct {
	store   *storage.Store
	root    string
	catalog *state.Catalog
	hub     *eventHub

	catMu sync.Mutex // serialises Snapshot + Replace so catalogue updates cannot arrive out of order

	// book (Week 10, cluster mode) versions every commit under the per-name
	// ownership rule shared with remote installs. Nil outside cluster mode.
	book *versionBook
}

func newFileService(dataDir string, maxBytes int64, catalog *state.Catalog, hub *eventHub) (*fileService, error) {
	root := filepath.Join(dataDir, "files")
	st, err := storage.New(root, maxBytes)
	if err != nil {
		return nil, fmt.Errorf("open storage %s: %w", root, err)
	}
	return &fileService{store: st, root: root, catalog: catalog, hub: hub}, nil
}

// refreshCatalog copies the committed metadata into the CW1 catalogue. The
// modification time is descriptive only (it is never used for ordering).
func (f *fileService) refreshCatalog() error {
	f.catMu.Lock()
	defer f.catMu.Unlock()
	list, err := f.store.Snapshot()
	if err != nil {
		return err
	}
	out := make([]model.FileMetadata, 0, len(list))
	for _, m := range list {
		var mod int64
		if info, err := os.Stat(filepath.Join(f.root, m.Name)); err == nil {
			mod = info.ModTime().Unix()
		}
		out = append(out, model.FileMetadata{Name: m.Name, Size: m.Size, SHA256: m.SHA256, ModifiedUnix: mod})
	}
	return f.catalog.Replace(out)
}

// commit stores one verified upload, refreshes the catalogue and then
// publishes file.added. A delivery problem is reported but never undoes the
// commit: the stored file exists whatever happens to the notification.
func (f *fileService) commit(ctx context.Context, name string, r io.Reader, size int64, sha string) (storage.Metadata, bool, events.Delivery, error) {
	_, existed := f.store.Get(name)
	put := func() (storage.Metadata, error) { return f.store.Put(ctx, name, r, size, sha) }
	var m storage.Metadata
	var err error
	if f.book != nil {
		var v syncstate.Versioned
		v, err = f.book.localCommit(ctx, name, put)
		m = v.Metadata
		if err != nil && m.Name != "" {
			// bytes committed, version record not persisted: reported, and
			// the restart rule gives the file a fresh local version
			_ = f.refreshCatalog()
			return m, !existed, events.Delivery{}, err
		}
	} else {
		m, err = put()
	}
	if err != nil {
		return storage.Metadata{}, false, events.Delivery{}, err
	}
	if err := f.refreshCatalog(); err != nil {
		return m, !existed, events.Delivery{}, fmt.Errorf("catalogue refresh: %w", err)
	}
	_, d := f.hub.publishWith(KindFileAdded, name)
	return m, !existed, d, nil
}

// handle serves PUT and GET on /v1/files/{name}.
func (f *fileService) handle(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	switch r.Method {
	case http.MethodPut:
		f.upload(w, r, name)
	case http.MethodGet, http.MethodHead:
		f.download(w, r, name)
	default:
		w.Header().Set("Allow", "GET, HEAD, PUT")
		httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
	}
}

// upload: the client states the size (Content-Length) and the SHA-256
// (X-Content-SHA256) it is sending; the store checks both against the bytes
// that actually arrive. The HTTP server's read timeout bounds the body read.
func (f *fileService) upload(w http.ResponseWriter, r *http.Request, name string) {
	if storage.ValidateName(name) != nil {
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_file_name")
		return
	}
	sha := r.Header.Get("X-Content-SHA256")
	if !storage.ValidSHA256(sha) {
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_sha256_header")
		return
	}
	if r.ContentLength < 0 {
		httpapi.ErrorJSON(w, http.StatusLengthRequired, "length_required")
		return
	}
	if r.ContentLength > f.store.MaxBytes() {
		httpapi.ErrorJSON(w, http.StatusRequestEntityTooLarge, "file_too_large")
		return
	}
	body := http.MaxBytesReader(w, r.Body, f.store.MaxBytes()+1)
	m, created, d, err := f.commit(r.Context(), name, body, r.ContentLength, sha)
	switch {
	case err == nil:
		code := http.StatusOK
		if created {
			code = http.StatusCreated
		}
		httpapi.WriteJSON(w, code, map[string]any{"file": m, "event": map[string]int{"delivered": d.Delivered, "dropped": d.Dropped}})
	case m.Name != "": // committed, but the catalogue refresh failed
		httpapi.ErrorJSON(w, http.StatusInternalServerError, "catalogue_refresh_failed")
	case errors.Is(err, storage.ErrIntegrity):
		httpapi.ErrorJSON(w, http.StatusUnprocessableEntity, "integrity_failed")
	case errors.Is(err, storage.ErrTooLarge):
		httpapi.ErrorJSON(w, http.StatusRequestEntityTooLarge, "file_too_large")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		httpapi.ErrorJSON(w, http.StatusRequestTimeout, "upload_cancelled")
	default:
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpapi.ErrorJSON(w, http.StatusRequestEntityTooLarge, "file_too_large")
			return
		}
		httpapi.ErrorJSON(w, http.StatusInternalServerError, "storage_error")
	}
}

func (f *fileService) download(w http.ResponseWriter, r *http.Request, name string) {
	if storage.ValidateName(name) != nil {
		httpapi.ErrorJSON(w, http.StatusBadRequest, "invalid_file_name")
		return
	}
	rc, m, err := f.store.Open(name)
	if errors.Is(err, os.ErrNotExist) {
		httpapi.ErrorJSON(w, http.StatusNotFound, "file_not_found")
		return
	}
	if err != nil {
		httpapi.ErrorJSON(w, http.StatusInternalServerError, "storage_error")
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(m.Size, 10))
	w.Header().Set("X-Content-SHA256", m.SHA256)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.CopyN(w, rc, m.Size)
	}
}

// listOnly serves GET /v1/files in storage mode; registration of metadata
// without content (the Week 6 route) is not allowed next to real storage.
func listOnly(catalog *state.Catalog) http.HandlerFunc {
	return httpapi.Files(catalog)
}
