// Package ota serves over-the-air JavaScript updates for the TeslaHelper app
// (Expo Updates protocol v0/v1), adapted from DREIA Members' cmd/ota.go.
//
// Each uploaded `expo export` lives unpacked in <Dir>/<id>/ with an info file
// describing it. Per runtime version at most one update is active:
// "published" (serve its bundle) or "rollback" (tell apps to go back to the
// bundle embedded in the binary). The manifest and asset endpoints are public,
// as expo-updates cannot send the app's token; the HTTP layer in
// internal/server guards the management operations.
package ota

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxUploadBytes stays under PocketBase's default 32 MB body limit.
	MaxUploadBytes       = 30 << 20
	maxUncompressedBytes = 120 << 20
	maxZipFiles          = 5000

	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusRollback  = "rollback"

	infoFile = "ota-info.json"
)

var (
	errInvalidZip   = errors.New("invalid expo export zip")
	errInvalidAsset = errors.New("invalid asset path")
)

type exportMetadata struct {
	FileMetadata map[string]platformMetadata `json:"fileMetadata"`
}

type platformMetadata struct {
	Bundle string       `json:"bundle"`
	Assets []assetEntry `json:"assets"`
}

type assetEntry struct {
	Path string `json:"path"`
	Ext  string `json:"ext"`
}

type manifestAsset struct {
	Hash        string `json:"hash"`
	Key         string `json:"key"`
	ContentType string `json:"contentType"`
	// Always present: iOS expo-updates requires the key on every asset.
	FileExtension string `json:"fileExtension"`
	URL           string `json:"url"`
}

type manifest struct {
	ID             string            `json:"id"`
	CreatedAt      string            `json:"createdAt"`
	RuntimeVersion string            `json:"runtimeVersion"`
	LaunchAsset    manifestAsset     `json:"launchAsset"`
	Assets         []manifestAsset   `json:"assets"`
	Metadata       map[string]string `json:"metadata"`
	Extra          map[string]any    `json:"extra"`
}

// Info is <Dir>/<id>/ota-info.json, and what the list endpoint returns.
type Info struct {
	ID             string   `json:"id"`
	RuntimeVersion string   `json:"runtime_version"`
	Status         string   `json:"status"`
	Notes          string   `json:"notes"`
	UpdateID       string   `json:"update_id"`
	Created        string   `json:"created"`
	PublishedAt    string   `json:"published_at,omitempty"`
	Platforms      []string `json:"platforms"`
	Bytes          int64    `json:"bytes"`
}

// Error is a failure with the HTTP status and message the caller should
// return verbatim.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

func userError(status int, msg string) error { return &Error{Status: status, Message: msg} }

// Manager owns one update directory. Its mutex serializes uploads, deletes
// and status changes so two activations never leave two active updates.
type Manager struct {
	Dir    string
	Logger *slog.Logger

	mu sync.Mutex
}

func (m *Manager) log() *slog.Logger {
	if m.Logger != nil {
		return m.Logger
	}
	return slog.Default()
}

// ValidID reports whether id has the shape Import mints (16 hex digits).
func ValidID(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (m *Manager) readInfo(id string) (Info, error) {
	var info Info
	raw, err := os.ReadFile(filepath.Join(m.Dir, id, infoFile))
	if err != nil {
		return info, err
	}
	err = json.Unmarshal(raw, &info)
	return info, err
}

func (m *Manager) writeInfo(info Info) error {
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(m.Dir, info.ID, infoFile+".tmp")
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(m.Dir, info.ID, infoFile))
}

// List returns every stored update, newest first.
func (m *Manager) List() ([]Info, error) {
	entries, err := os.ReadDir(m.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return []Info{}, nil
	}
	if err != nil {
		return nil, err
	}
	items := []Info{}
	for _, e := range entries {
		if !e.IsDir() || !ValidID(e.Name()) {
			continue
		}
		if info, err := m.readInfo(e.Name()); err == nil {
			items = append(items, info)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Created > items[j].Created })
	return items, nil
}

// Delete removes an update; os.ErrNotExist when there is none.
func (m *Manager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dir := filepath.Join(m.Dir, id)
	if _, err := os.Stat(filepath.Join(dir, infoFile)); err != nil {
		return os.ErrNotExist
	}
	return os.RemoveAll(dir)
}

// Import unpacks, validates and stores an `npm run ota` zip as a draft, then
// publishes it when asked. Failures are *Error values carrying the status
// and message to return.
func (m *Manager) Import(upload io.Reader, runtimeVersion, notes string, publish bool) (Info, error) {
	runtimeVersion = sanitizeRuntimeVersion(runtimeVersion)
	if runtimeVersion == "" {
		return Info{}, userError(400, "runtime_version is required (the app version, e.g. 0.3.0)")
	}
	notes = strings.TrimSpace(notes)
	if len(notes) > 2000 {
		notes = notes[:2000]
	}

	tmpZip, err := os.CreateTemp("", "ota-upload-*.zip")
	if err != nil {
		return Info{}, userError(500, "could not store upload")
	}
	defer os.Remove(tmpZip.Name())
	if _, err := io.Copy(tmpZip, upload); err != nil {
		tmpZip.Close()
		return Info{}, userError(400, "could not read the zip")
	}
	tmpZip.Close()

	tmpDir, err := os.MkdirTemp("", "ota-unpack-*")
	if err != nil {
		return Info{}, userError(500, "could not unpack upload")
	}
	defer os.RemoveAll(tmpDir)
	if err := unzipExport(tmpZip.Name(), tmpDir); err != nil {
		return Info{}, userError(400, err.Error())
	}
	root, err := findExportRoot(tmpDir)
	if err != nil {
		return Info{}, userError(400, err.Error())
	}
	metaBytes, err := os.ReadFile(filepath.Join(root, "metadata.json"))
	if err != nil {
		return Info{}, userError(400, "zip is missing metadata.json; upload the output of npm run ota")
	}
	platforms, err := validateExport(root, metaBytes)
	if err != nil {
		return Info{}, userError(400, err.Error())
	}

	id := randomHex(8)
	info := Info{
		ID:             id,
		RuntimeVersion: runtimeVersion,
		Status:         StatusDraft,
		Notes:          notes,
		UpdateID:       sha256HexToUUID(sha256Hex(metaBytes)),
		Created:        formatISO8601(time.Now()),
		Platforms:      platforms,
		Bytes:          dirSize(root),
	}
	m.mu.Lock()
	dest := filepath.Join(m.Dir, id)
	if err := copyDir(root, dest); err != nil {
		m.mu.Unlock()
		_ = os.RemoveAll(dest)
		return Info{}, userError(500, "could not store the update")
	}
	err = m.writeInfo(info)
	m.mu.Unlock()
	if err != nil {
		_ = os.RemoveAll(dest)
		return Info{}, userError(500, "could not store the update")
	}
	if publish {
		if info, err = m.Activate(id, StatusPublished); err != nil {
			return Info{}, userError(500, "uploaded, but publishing failed")
		}
	}
	m.log().Info("ota upload", "id", id, "runtime", runtimeVersion, "status", info.Status, "bytes", info.Bytes)
	return info, nil
}

// Activate makes id the active update for its runtime (published or
// rollback) and returns any other active one for that runtime to draft.
// Each activation mints a new update ID and time, so apps always see it as
// newer (expo-updates only takes an update newer than what it runs).
func (m *Manager) Activate(id, status string) (Info, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	info, err := m.readInfo(id)
	if err != nil {
		return info, err
	}
	// Write the new active one first: lookups take the newest published_at,
	// so phones never see a moment with no active update.
	info.Status = status
	info.PublishedAt = formatISO8601(time.Now())
	info.UpdateID = newUpdateID()
	if err := m.writeInfo(info); err != nil {
		return info, err
	}
	all, err := m.List()
	if err != nil {
		return info, err
	}
	for _, other := range all {
		if other.ID != id && other.RuntimeVersion == info.RuntimeVersion && other.Status != StatusDraft {
			other.Status = StatusDraft
			if err := m.writeInfo(other); err != nil {
				return info, err
			}
		}
	}
	return info, nil
}

// active is the newest published/rollback update for a runtime, if any.
func (m *Manager) active(runtimeVersion string) (*Info, error) {
	all, err := m.List()
	if err != nil {
		return nil, err
	}
	var best *Info
	for i := range all {
		u := &all[i]
		if u.RuntimeVersion != runtimeVersion || u.Status == StatusDraft {
			continue
		}
		if best == nil || u.PublishedAt > best.PublishedAt {
			best = u
		}
	}
	return best, nil
}
