package ota

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// ---------------------------------------------------------------- protocol
func writeDirective(w http.ResponseWriter, protocolVersion int, directive map[string]any) {
	body, _ := json.Marshal(directive)
	writeMultipart(w, protocolVersion, "directive", body)
}

func writeMultipart(w http.ResponseWriter, protocolVersion int, part string, body []byte) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(textproto.MIMEHeader)
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"`, part))
	h.Set("Content-Type", "application/json; charset=utf-8")
	pw, err := mw.CreatePart(h)
	if err == nil {
		_, err = pw.Write(body)
	}
	if err == nil {
		err = mw.Close()
	}
	if err != nil {
		fail(w, 500, "could not encode response")
		return
	}
	setManifestHeaders(w, protocolVersion)
	w.Header().Set("Content-Type", "multipart/mixed; boundary="+mw.Boundary())
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(buf.Bytes())
}

func setManifestHeaders(w http.ResponseWriter, protocolVersion int) {
	w.Header().Set("expo-protocol-version", fmt.Sprintf("%d", protocolVersion))
	w.Header().Set("expo-sfv-version", "0")
	w.Header().Set("cache-control", "private, max-age=0")
}

func parseProtocolVersion(raw string) (int, error) {
	switch strings.TrimSpace(raw) {
	case "", "1":
		return 1, nil
	case "0":
		return 0, nil
	}
	return 0, errors.New("unsupported protocol version; expected 0 or 1")
}

func firstHeaderOrQuery(r *http.Request, header, query string) string {
	if v := strings.TrimSpace(r.Header.Get(header)); v != "" {
		return v
	}
	return strings.TrimSpace(r.URL.Query().Get(query))
}

// requestOrigin is the public origin the phone used (behind the tunnel the
// forwarded headers carry it).
func requestOrigin(r *http.Request) string {
	first := func(v string) string {
		v, _, _ = strings.Cut(v, ",")
		return strings.TrimSpace(v)
	}
	proto := strings.ToLower(first(r.Header.Get("X-Forwarded-Proto")))
	if proto != "http" && proto != "https" {
		proto = "http"
		if r.TLS != nil {
			proto = "https"
		}
	}
	host := first(r.Header.Get("X-Forwarded-Host"))
	if host == "" || strings.ContainsAny(host, " /\\@?#") {
		host = r.Host
	}
	return proto + "://" + host
}

func scopeKey(origin string) string {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(strings.TrimSpace(origin), "/")
	}
	return u.Scheme + "://" + u.Host
}

func sanitizeRuntimeVersion(v string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(v) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func ParseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// iOS parses createdAt as YYYY-MM-DDTHH:mm:ss.sssZ; anything else crashes it.
func formatISO8601(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func sha256HexToUUID(h string) string {
	if len(h) < 32 {
		h += strings.Repeat("0", 32-len(h))
	}
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

func newUpdateID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return sha256HexToUUID(sha256Hex([]byte(time.Now().UTC().Format(time.RFC3339Nano))))
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// fail writes the JSON error shape the rest of the API uses.
func fail(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"detail": detail})
}
