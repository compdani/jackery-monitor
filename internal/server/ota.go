package server

// HTTP glue for over-the-air app updates; the Expo Updates protocol, the
// update store and its locking live in internal/ota.

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/compdani/jackery-monitor/internal/ota"
)

// otaManager returns the update store under the PocketBase data directory.
func (s *Server) otaManager() *ota.Manager {
	s.otaOnce.Do(func() {
		s.ota = &ota.Manager{Dir: filepath.Join(s.Store.App.DataDir(), "ota"), Logger: s.Store.App.Logger()}
	})
	return s.ota
}

// otaPublic serves the two endpoints the app's expo-updates calls.
func (s *Server) otaPublic(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case "/api/expo-updates/manifest", "/api/expo-updates/assets":
	default:
		return false
	}
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return true
	}
	if r.URL.Path == "/api/expo-updates/manifest" {
		s.otaManager().ServeManifest(w, r)
	} else {
		s.otaManager().ServeAsset(w, r)
	}
	return true
}

// otaRoutes are the authenticated management endpoints:
//
//	GET    /api/ota/updates               list
//	POST   /api/ota/updates               upload (multipart: bundle_zip, runtime_version, notes, publish)
//	POST   /api/ota/updates/{id}/publish  make it the active update for its runtime
//	POST   /api/ota/updates/{id}/rollback tell apps on its runtime to use the embedded bundle
//	DELETE /api/ota/updates/{id}
func (s *Server) otaRoutes(w http.ResponseWriter, r *http.Request) bool {
	p := r.URL.Path
	if p != "/api/ota/updates" && !strings.HasPrefix(p, "/api/ota/updates/") {
		return false
	}
	m := s.otaManager()
	if p == "/api/ota/updates" {
		switch r.Method {
		case http.MethodGet:
			items, err := m.List()
			if err != nil {
				fail(w, 500, "could not list updates")
				return true
			}
			jsonOut(w, 200, items)
		case http.MethodPost:
			s.otaUpload(w, r)
		default:
			fail(w, 405, "method not allowed")
		}
		return true
	}
	id, action, _ := strings.Cut(strings.TrimPrefix(p, "/api/ota/updates/"), "/")
	if !ota.ValidID(id) {
		fail(w, 404, "update not found")
		return true
	}
	switch {
	case r.Method == http.MethodDelete && action == "":
		err := m.Delete(id)
		if errors.Is(err, os.ErrNotExist) {
			fail(w, 404, "update not found")
			return true
		}
		if err != nil {
			fail(w, 500, "could not delete update")
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true})
	case r.Method == http.MethodPost && (action == "publish" || action == "rollback"):
		status := ota.StatusPublished
		if action == "rollback" {
			status = ota.StatusRollback
		}
		info, err := m.Activate(id, status)
		if errors.Is(err, os.ErrNotExist) {
			fail(w, 404, "update not found")
			return true
		}
		if err != nil {
			fail(w, 500, "could not change the update")
			return true
		}
		jsonOut(w, 200, info)
	default:
		fail(w, 405, "method not allowed")
	}
	return true
}

func (s *Server) otaUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, ota.MaxUploadBytes)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		fail(w, 400, "upload must be a multipart form under 30 MB with bundle_zip")
		return
	}
	upload, _, err := r.FormFile("bundle_zip")
	if err != nil {
		fail(w, 400, "bundle_zip is required")
		return
	}
	defer upload.Close()
	info, err := s.otaManager().Import(upload, r.FormValue("runtime_version"), r.FormValue("notes"), ota.ParseBool(r.FormValue("publish")))
	var oe *ota.Error
	if errors.As(err, &oe) {
		fail(w, oe.Status, oe.Message)
		return
	}
	if err != nil {
		fail(w, 500, "could not store the update")
		return
	}
	jsonOut(w, 200, info)
}
