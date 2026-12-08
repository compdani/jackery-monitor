package ota

import (
	"archive/zip"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// ---------------------------------------------------------------- export files
func unzipExport(zipPath, dest string) error {
	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("%w: not a zip file", errInvalidZip)
	}
	defer reader.Close()
	if len(reader.File) > maxZipFiles {
		return fmt.Errorf("%w: too many files", errInvalidZip)
	}
	var written int64 // actual bytes written; zip headers are not trusted
	for _, f := range reader.File {
		name := filepath.ToSlash(f.Name)
		if base := path.Base(name); base == ".DS_Store" || strings.HasPrefix(name, "__MACOSX/") || strings.Contains(name, "/__MACOSX/") {
			continue
		}
		target, err := resolveAsset(dest, name)
		if err != nil {
			return fmt.Errorf("%w: illegal path %q", errInvalidZip, f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if f.UncompressedSize64 > maxUncompressedBytes {
			return fmt.Errorf("%w: too large when unpacked", errInvalidZip)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			src.Close()
			return err
		}
		n, err := io.Copy(out, io.LimitReader(src, maxUncompressedBytes-written+1))
		out.Close()
		src.Close()
		if err != nil {
			return err
		}
		written += n
		if written > maxUncompressedBytes {
			return fmt.Errorf("%w: too large when unpacked", errInvalidZip)
		}
	}
	return nil
}

func findExportRoot(unpacked string) (string, error) {
	var found []string
	err := filepath.Walk(unpacked, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if b := info.Name(); b == "__MACOSX" || (strings.HasPrefix(b, ".") && p != unpacked) {
				return filepath.SkipDir
			}
			return nil
		}
		if info.Name() == "metadata.json" {
			found = append(found, filepath.Dir(p))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(found) == 0 {
		return "", errors.New("zip is missing metadata.json; upload the output of npm run ota")
	}
	sort.Slice(found, func(i, j int) bool { return len(found[i]) < len(found[j]) })
	return found[0], nil
}

// validateExport checks the export is complete and safe and returns its
// platforms. An iOS-only export is fine (the app is iPhone-only).
func validateExport(root string, metaBytes []byte) ([]string, error) {
	var metadata exportMetadata
	if err := json.Unmarshal(metaBytes, &metadata); err != nil {
		return nil, errors.New("metadata.json is not valid JSON")
	}
	raw, err := os.ReadFile(filepath.Join(root, "expoConfig.json"))
	if err != nil {
		return nil, errors.New("zip is missing expoConfig.json; use npm run ota (expo export alone is not enough)")
	}
	var expoConfig map[string]any
	if err := json.Unmarshal(raw, &expoConfig); err != nil {
		return nil, errors.New("expoConfig.json is not valid JSON")
	}
	if !hasScheme(expoConfig["scheme"]) {
		return nil, errors.New("expoConfig.json is missing scheme (expo-linking needs it under OTA)")
	}
	var platforms []string
	for _, platform := range []string{"ios", "android"} {
		meta, ok := metadata.FileMetadata[platform]
		if !ok {
			continue
		}
		if strings.TrimSpace(meta.Bundle) == "" {
			return nil, fmt.Errorf("metadata.json has no %s bundle", platform)
		}
		files := []string{meta.Bundle}
		for _, a := range meta.Assets {
			if strings.TrimSpace(a.Path) != "" {
				files = append(files, a.Path)
			}
		}
		for _, f := range files {
			full, err := resolveAsset(root, f)
			if err != nil {
				return nil, fmt.Errorf("illegal path %s", f)
			}
			if _, err := os.Stat(full); err != nil {
				return nil, fmt.Errorf("zip is missing %s", f)
			}
		}
		platforms = append(platforms, platform)
	}
	if len(platforms) == 0 {
		return nil, errors.New("metadata.json has no ios or android bundle")
	}
	return platforms, nil
}

// The app config may list several schemes; any non-empty one will do.
func hasScheme(v any) bool {
	switch s := v.(type) {
	case string:
		return strings.TrimSpace(s) != ""
	case []any:
		for _, x := range s {
			if str, ok := x.(string); ok && strings.TrimSpace(str) != "" {
				return true
			}
		}
	}
	return false
}

func resolveAsset(root, asset string) (string, error) {
	trimmed := strings.TrimSpace(asset)
	if trimmed == "" {
		return "", errInvalidAsset
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if path.IsAbs(normalized) || filepath.IsAbs(trimmed) {
		return "", errInvalidAsset
	}
	for _, part := range strings.Split(normalized, "/") {
		if part == ".." {
			return "", errInvalidAsset
		}
	}
	rel := strings.TrimPrefix(path.Clean("/"+normalized), "/")
	if rel == "" || rel == "." {
		return "", errInvalidAsset
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absFull, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	if absFull != absRoot && !strings.HasPrefix(absFull, absRoot+string(os.PathSeparator)) {
		return "", errInvalidAsset
	}
	return absFull, nil
}

func fileToManifestAsset(root, filePath, ext string, isLaunch bool, origin, id string) (manifestAsset, error) {
	full, err := resolveAsset(root, filePath)
	if err != nil {
		return manifestAsset{}, err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return manifestAsset{}, err
	}
	if ext == "" {
		ext = strings.TrimPrefix(filepath.Ext(full), ".")
	}
	sum := sha256.Sum256(data)
	q := url.Values{"updateId": {id}, "asset": {filepath.ToSlash(filePath)}}
	a := manifestAsset{
		Hash:        base64.RawURLEncoding.EncodeToString(sum[:]),
		Key:         fmt.Sprintf("%x", md5.Sum(data)),
		ContentType: assetContentType(ext, isLaunch),
		URL:         strings.TrimRight(origin, "/") + "/api/expo-updates/assets?" + q.Encode(),
	}
	if isLaunch {
		a.FileExtension = ".bundle"
	} else if ext != "" {
		a.FileExtension = "." + strings.TrimPrefix(ext, ".")
	}
	return a, nil
}

func assetContentType(ext string, isLaunch bool) string {
	if isLaunch {
		return "application/javascript"
	}
	switch strings.ToLower(strings.TrimPrefix(ext, ".")) {
	case "png":
		return "image/png"
	case "jpg", "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	case "svg":
		return "image/svg+xml"
	case "ttf":
		return "font/ttf"
	case "otf":
		return "font/otf"
	case "json":
		return "application/json"
	case "js", "hbc":
		return "application/javascript"
	}
	if t := mime.TypeByExtension("." + ext); t != "" {
		return t
	}
	return "application/octet-stream"
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func readJSONFile(p string) (any, error) {
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var v any
	return v, json.Unmarshal(data, &v)
}

func copyDir(src, dest string) error {
	return filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = io.Copy(out, in)
		return err
	})
}

func dirSize(root string) int64 {
	var n int64
	_ = filepath.Walk(root, func(_ string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			n += info.Size()
		}
		return nil
	})
	return n
}
