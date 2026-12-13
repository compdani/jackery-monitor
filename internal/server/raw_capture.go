package server

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/compdani/jackery-monitor/internal/ecoflow"
	numutil "github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// Raw capture records device messages exactly as they arrive (before any
// field is picked out) so undocumented values, such as energy counters, can
// be found offline. It is off by default, stops itself after the chosen
// duration or size, and never feeds energy totals.
const (
	rawCaptureKey      = "raw_capture"
	rawCaptureMaxBytes = 200 << 20
	rawCaptureMaxHours = 72
	rawCaptureQueue    = 4096
	rawCaptureFlush    = 2 * time.Second
)

type rawRecord struct {
	sn, source, kind string
	ts               float64
	payload          []byte
}

type rawCapture struct {
	once    sync.Once
	until   atomic.Int64 // unix seconds; 0 = off
	bytes   atomic.Int64 // stored payload bytes, refreshed on start and per flush
	dropped atomic.Int64
	queue   chan rawRecord
}

func (c *rawCapture) init() { c.once.Do(func() { c.queue = make(chan rawRecord, rawCaptureQueue) }) }

func (c *rawCapture) active() bool {
	u := c.until.Load()
	return u > 0 && time.Now().Unix() < u
}

func (s *Server) rawRecord(source, kind, sn string, body any) {
	if !s.raw.active() {
		return
	}
	b, err := json.Marshal(body)
	if err != nil {
		return
	}
	s.raw.init()
	select {
	case s.raw.queue <- rawRecord{sn: sn, source: source, kind: kind, ts: float64(time.Now().UnixNano()) / 1e9, payload: b}:
	default:
		s.raw.dropped.Add(1)
	}
}

// rawEcoFlow keeps the undecoded bytes as well: fields missing from the
// vendored protobuf schema exist only there.
func (s *Server) rawEcoFlow(sn, topic string, payload []byte, params ecoflow.Params) {
	if !s.raw.active() {
		return
	}
	body := map[string]any{"topic": topic, "params": params, "bytes": len(payload)}
	if json.Valid(payload) {
		body["json"] = json.RawMessage(payload)
	} else {
		body["raw_b64"] = base64.StdEncoding.EncodeToString(payload)
		body["cmds"] = ecoflow.PeekHeaderCmds(payload)
	}
	s.rawRecord("ecoflow", "mqtt", sn, body)
}

func (s *Server) rawJackery(kind, sn string, body any) {
	if str, ok := body.(string); ok && !utf8.ValidString(str) {
		body = map[string]any{"raw_b64": base64.StdEncoding.EncodeToString([]byte(str))}
	}
	s.rawRecord("jackery", kind, sn, body)
}

func (s *Server) rawState() (map[string]any, error) {
	v, err := s.Store.Get("settings", rawCaptureKey)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{}, nil
	}
	return v, err
}

func (s *Server) rawStop(reason string) {
	s.raw.until.Store(0)
	state, err := s.rawState()
	if err != nil {
		slog.Warn("raw capture stop", "err", err)
		return
	}
	if numutil.FloatFrom(state, "until") == 0 {
		return
	}
	state["until"] = 0.0
	state["stopped"] = float64(time.Now().Unix())
	state["stopped_reason"] = reason
	if err := s.Store.Put("settings", rawCaptureKey, "", state); err != nil {
		slog.Warn("raw capture stop", "err", err)
	}
}

func (s *Server) rawStoredBytes(ctx context.Context) (int64, error) {
	var n struct {
		B int64 `db:"b"`
	}
	err := s.Store.App.DB().NewQuery("SELECT coalesce(sum(bytes),0) AS b FROM raw_captures").WithContext(ctx).One(&n)
	return n.B, err
}

// RawCaptureLoop resumes a capture that was running before a restart and
// writes queued messages in small batches off the MQTT callbacks.
func (s *Server) RawCaptureLoop(ctx context.Context) {
	s.raw.init()
	if state, err := s.rawState(); err == nil {
		if u := int64(numutil.FloatFrom(state, "until")); u > time.Now().Unix() {
			if b, err := s.rawStoredBytes(ctx); err == nil {
				s.raw.bytes.Store(b)
			}
			s.raw.until.Store(u)
		}
	}
	tick := time.NewTicker(rawCaptureFlush)
	defer tick.Stop()
	batch := []rawRecord{}
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-s.raw.queue:
			batch = append(batch, r)
			if len(batch) < 500 {
				continue
			}
		case <-tick.C:
		}
		if u := s.raw.until.Load(); u > 0 && time.Now().Unix() >= u {
			s.rawStop("time limit reached")
		}
		if len(batch) == 0 {
			continue
		}
		if err := s.rawWrite(ctx, batch); err != nil {
			if ctx.Err() != nil {
				return
			}
			slog.Warn("raw capture write", "err", err, "rows", len(batch))
		}
		batch = batch[:0]
		if s.raw.bytes.Load() >= rawCaptureMaxBytes {
			s.rawStop("size limit reached")
		}
	}
}

func (s *Server) rawWrite(ctx context.Context, batch []rawRecord) error {
	var added int64
	err := s.Store.App.RunInTransaction(func(app core.App) error {
		added = 0
		for _, r := range batch {
			_, err := app.DB().NewQuery(`INSERT INTO raw_captures (id,device_sn,ts,source,kind,payload,bytes)
 VALUES ({:id},{:sn},{:ts},{:source},{:kind},{:payload},{:bytes})`).WithContext(ctx).Bind(dbx.Params{
				"id": store.ID()[:15], "sn": r.sn, "ts": r.ts, "source": r.source, "kind": r.kind,
				"payload": string(r.payload), "bytes": len(r.payload),
			}).Execute()
			if err != nil {
				return err
			}
			added += int64(len(r.payload))
		}
		return nil
	})
	if err == nil {
		s.raw.bytes.Add(added)
	}
	return err
}

func (s *Server) rawStatus(ctx context.Context) (map[string]any, error) {
	state, err := s.rawState()
	if err != nil {
		return nil, err
	}
	var devices []struct {
		SN     string  `db:"device_sn" json:"device_sn"`
		Source string  `db:"source" json:"source"`
		Kind   string  `db:"kind" json:"kind"`
		Rows   int64   `db:"rows" json:"rows"`
		Bytes  int64   `db:"bytes" json:"bytes"`
		First  float64 `db:"first" json:"first"`
		Last   float64 `db:"last" json:"last"`
	}
	err = s.Store.App.DB().NewQuery(`SELECT device_sn,source,kind,count(*) AS rows,coalesce(sum(bytes),0) AS bytes,min(ts) AS first,max(ts) AS last
 FROM raw_captures GROUP BY device_sn,source,kind ORDER BY source,device_sn,kind`).WithContext(ctx).All(&devices)
	if err != nil {
		return nil, err
	}
	var rows, bytes int64
	for _, d := range devices {
		rows += d.Rows
		bytes += d.Bytes
	}
	until := s.raw.until.Load()
	return map[string]any{
		"active": s.raw.active(), "until": until, "started": state["started"],
		"stopped": state["stopped"], "stopped_reason": state["stopped_reason"],
		"rows": rows, "bytes": bytes, "max_bytes": rawCaptureMaxBytes, "max_hours": rawCaptureMaxHours,
		"dropped": s.raw.dropped.Load(), "groups": devices,
	}, nil
}

// rawCaptureRoutes:
//
//	GET    /api/raw_capture         status
//	POST   /api/raw_capture         {"enabled": bool, "hours": n}
//	DELETE /api/raw_capture         delete everything recorded
//	GET    /api/raw_capture/export  gzipped JSON lines, oldest first
func (s *Server) rawCaptureRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	switch {
	case r.URL.Path == "/api/raw_capture" && r.Method == "GET":
	case r.URL.Path == "/api/raw_capture" && r.Method == "POST":
		if on, _ := b["enabled"].(bool); on {
			hours := numutil.FloatFrom(b, "hours")
			if hours <= 0 || hours > rawCaptureMaxHours {
				fail(w, 400, fmt.Sprintf("hours must be between 1 and %d", rawCaptureMaxHours))
				return true
			}
			stored, err := s.rawStoredBytes(r.Context())
			if err != nil {
				storageError(w, err)
				return true
			}
			if stored >= rawCaptureMaxBytes {
				fail(w, 409, "the recording is full; export it and delete it first")
				return true
			}
			now := time.Now()
			until := now.Add(time.Duration(hours * float64(time.Hour))).Unix()
			state := map[string]any{"until": float64(until), "started": float64(now.Unix()), "hours": hours}
			if err := s.Store.Put("settings", rawCaptureKey, "", state); err != nil {
				storageError(w, err)
				return true
			}
			s.raw.dropped.Store(0)
			s.raw.bytes.Store(stored)
			s.raw.init()
			s.raw.until.Store(until)
		} else {
			s.rawStop("stopped by you")
		}
	case r.URL.Path == "/api/raw_capture" && r.Method == "DELETE":
		if s.raw.active() {
			fail(w, 409, "stop recording before deleting it")
			return true
		}
		if _, err := s.Store.App.DB().NewQuery("DELETE FROM raw_captures").WithContext(r.Context()).Execute(); err != nil {
			storageError(w, err)
			return true
		}
		s.raw.bytes.Store(0)
		s.raw.dropped.Store(0)
	case r.URL.Path == "/api/raw_capture/export" && r.Method == "GET":
		s.rawExport(w, r)
		return true
	default:
		fail(w, 405, "method not allowed")
		return true
	}
	status, err := s.rawStatus(r.Context())
	if err != nil {
		storageError(w, err)
		return true
	}
	jsonOut(w, 200, status)
	return true
}

func (s *Server) rawExport(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Store.App.DB().NewQuery("SELECT device_sn,ts,source,kind,payload FROM raw_captures ORDER BY ts,rowid").WithContext(r.Context()).Rows()
	if err != nil {
		storageError(w, err)
		return
	}
	defer rows.Close()
	name := "raw-capture-" + time.Now().UTC().Format("20060102-150405") + ".jsonl.gz"
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.WriteHeader(200)
	zw := gzip.NewWriter(w)
	defer zw.Close()
	enc := json.NewEncoder(zw)
	for rows.Next() {
		var sn, source, kind, payload string
		var ts float64
		if err := rows.Scan(&sn, &ts, &source, &kind, &payload); err != nil {
			slog.Warn("raw capture export", "err", err)
			return
		}
		line := map[string]any{"device_sn": sn, "ts": ts, "time": time.Unix(0, int64(ts*1e9)).UTC().Format(time.RFC3339Nano), "source": source, "kind": kind, "payload": json.RawMessage(payload)}
		if err := enc.Encode(line); err != nil {
			return
		}
	}
}
