package ota

import (
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ServeManifest answers expo-updates' manifest request (public endpoint).
func (m *Manager) ServeManifest(w http.ResponseWriter, r *http.Request) {
	protocolVersion, err := parseProtocolVersion(firstHeaderOrQuery(r, "expo-protocol-version", "protocolVersion"))
	if err != nil {
		fail(w, 400, err.Error())
		return
	}
	platform := strings.ToLower(firstHeaderOrQuery(r, "expo-platform", "platform"))
	if platform != "ios" && platform != "android" {
		fail(w, 400, "unsupported platform; expected ios or android")
		return
	}
	runtimeVersion := firstHeaderOrQuery(r, "expo-runtime-version", "runtime-version")
	if runtimeVersion == "" {
		fail(w, 400, "no runtime version")
		return
	}
	currentID := strings.TrimSpace(r.Header.Get("expo-current-update-id"))
	embeddedID := strings.TrimSpace(r.Header.Get("expo-embedded-update-id"))

	info, err := m.active(runtimeVersion)
	if err != nil {
		m.log().Error("ota manifest lookup", "error", err)
		fail(w, 500, "could not look up updates")
		return
	}
	if info == nil {
		m.log().Info("ota manifest", "platform", platform, "runtime", runtimeVersion, "current", currentID, "decision", "none")
		noUpdate(w, protocolVersion)
		return
	}
	if info.Status == StatusRollback {
		if protocolVersion == 0 {
			fail(w, 400, "rollbacks need protocol version 1")
			return
		}
		if embeddedID != "" && strings.EqualFold(currentID, embeddedID) {
			writeDirective(w, protocolVersion, map[string]any{"type": "noUpdateAvailable"})
			return
		}
		m.log().Info("ota manifest", "platform", platform, "runtime", runtimeVersion, "decision", "rollback")
		writeDirective(w, protocolVersion, map[string]any{
			"type":       "rollBackToEmbedded",
			"parameters": map[string]any{"commitTime": info.PublishedAt},
		})
		return
	}

	root := filepath.Join(m.Dir, info.ID)
	metaBytes, err := os.ReadFile(filepath.Join(root, "metadata.json"))
	if err != nil {
		fail(w, 404, "update files are missing")
		return
	}
	var metadata exportMetadata
	if err := json.Unmarshal(metaBytes, &metadata); err != nil {
		fail(w, 500, "update metadata is invalid")
		return
	}
	pm, ok := metadata.FileMetadata[platform]
	if !ok || strings.TrimSpace(pm.Bundle) == "" {
		noUpdate(w, protocolVersion)
		return
	}
	if protocolVersion == 1 && currentID != "" && strings.EqualFold(currentID, info.UpdateID) {
		writeDirective(w, protocolVersion, map[string]any{"type": "noUpdateAvailable"})
		return
	}

	origin := requestOrigin(r)
	launch, err := fileToManifestAsset(root, pm.Bundle, "", true, origin, info.ID)
	if err != nil {
		fail(w, 500, "launch asset is missing")
		return
	}
	assets := make([]manifestAsset, 0, len(pm.Assets))
	for _, a := range pm.Assets {
		item, err := fileToManifestAsset(root, a.Path, a.Ext, false, origin, info.ID)
		if err != nil {
			fail(w, 500, "update asset is missing")
			return
		}
		assets = append(assets, item)
	}
	expoConfig, err := readJSONFile(filepath.Join(root, "expoConfig.json"))
	if err != nil {
		fail(w, 500, "update is missing expoConfig.json")
		return
	}
	body, err := json.Marshal(manifest{
		ID:             info.UpdateID,
		CreatedAt:      info.PublishedAt,
		RuntimeVersion: runtimeVersion,
		LaunchAsset:    launch,
		Assets:         assets,
		Metadata:       map[string]string{},
		Extra:          map[string]any{"scopeKey": scopeKey(origin), "expoClient": expoConfig},
	})
	if err != nil {
		fail(w, 500, "could not encode manifest")
		return
	}
	m.log().Info("ota manifest", "platform", platform, "runtime", runtimeVersion, "current", currentID, "decision", "manifest", "updateId", info.UpdateID, "assets", len(assets))
	writeMultipart(w, protocolVersion, "manifest", body)
}

// ServeAsset serves one bundle or asset of a stored update (public endpoint).
func (m *Manager) ServeAsset(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.URL.Query().Get("updateId"))
	asset := strings.TrimSpace(r.URL.Query().Get("asset"))
	if !ValidID(id) || asset == "" {
		fail(w, 400, "updateId and asset are required")
		return
	}
	root := filepath.Join(m.Dir, id)
	if _, err := os.Stat(filepath.Join(root, infoFile)); err != nil {
		fail(w, 404, "update not found")
		return
	}
	// Only the bundle and assets the export lists are served (not its
	// metadata, config or anything else that was in the zip).
	listed, launch, ext := listedAsset(root, asset)
	if !listed {
		fail(w, 404, "asset not found")
		return
	}
	full, err := resolveAsset(root, asset)
	if err != nil {
		fail(w, 400, "invalid asset path")
		return
	}
	st, err := os.Stat(full)
	if err != nil || st.IsDir() {
		fail(w, 404, "asset not found")
		return
	}
	w.Header().Set("Content-Type", assetContentType(ext, launch))
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeFile(w, r, full)
}

// listedAsset reports whether asset is a bundle or asset listed in the
// update's metadata.json, whether it is a launch bundle, and its extension.
func listedAsset(root, asset string) (listed, launch bool, ext string) {
	raw, err := os.ReadFile(filepath.Join(root, "metadata.json"))
	if err != nil {
		return false, false, ""
	}
	var metadata exportMetadata
	if json.Unmarshal(raw, &metadata) != nil {
		return false, false, ""
	}
	want := path.Clean(strings.ReplaceAll(asset, "\\", "/"))
	for _, pm := range metadata.FileMetadata {
		if path.Clean(pm.Bundle) == want {
			return true, true, strings.TrimPrefix(path.Ext(want), ".")
		}
		for _, a := range pm.Assets {
			if path.Clean(a.Path) == want {
				return true, false, a.Ext
			}
		}
	}
	return false, false, ""
}

// noUpdate answers "nothing for you": 204 on protocol 1, 404 on 0.
func noUpdate(w http.ResponseWriter, protocolVersion int) {
	setManifestHeaders(w, protocolVersion)
	if protocolVersion == 0 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
