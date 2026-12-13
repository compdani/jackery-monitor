package store

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	numutil "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// ThinInterval is how often a high-rate device keeps a reading.
const ThinInterval = 60.0

// ThinnedDevice reports whether a device's readings are condensed to one per
// ThinInterval. The Siseli inverter and EcoFlow Delta report every few
// seconds; Jackery devices already report about once a minute.
func ThinnedDevice(sn string) bool {
	return strings.HasPrefix(sn, "siseli:") || strings.HasPrefix(sn, "ecoflow:")
}

// averagedPower are the power fields energy is integrated from. A kept reading
// carries their time-weighted average since the previous kept reading, so
// integrating the kept readings gives (almost exactly) the same energy as
// integrating every reading. Everything else is the latest value.
var averagedPower = []string{"input_power_w", "output_power_w", "solar_input_w", "ac_input_w",
	"solar_charge_diverted_w", "transfer_in_w", "input_w", "output_w", "solar_w", "additional_solar_w"}

// zeroWhenMissing are averaged fields a reading leaves out when they are 0:
// a Siseli inverter only carries additional_solar_w while its linked
// EcoFlow's PV produces.
var zeroWhenMissing = map[string]bool{"additional_solar_w": true}

// SampleThinner condenses a time-ordered stream of one device's readings.
// Feed each reading to Add and store what it returns; call Flush at the end.
type SampleThinner struct {
	SN           string
	Interval     float64
	prev         map[string]any
	prevTS, kept float64
	sums, spans  map[string]float64
}

func (t *SampleThinner) reset() {
	t.sums, t.spans = map[string]float64{}, map[string]float64{}
}

// Add returns the readings to keep: none, the reading itself, or (after an
// outage) the pending average followed by the reading.
func (t *SampleThinner) Add(row map[string]any) []map[string]any {
	ts := numutil.FloatFrom(row, "ts")
	if t.prev == nil {
		t.reset()
		t.prev, t.prevTS, t.kept = row, ts, ts
		return []map[string]any{row}
	}
	dt := ts - t.prevTS
	if dt <= 0 {
		return nil // duplicate or late: the stream already moved past it
	}
	if dt > energyGap(t.SN, t.prev, row) {
		// An outage stays an outage: close the segment, start a new one.
		out := []map[string]any{}
		if pending := t.Flush(); pending != nil {
			out = append(out, pending)
		}
		t.reset()
		t.prev, t.prevTS, t.kept = row, ts, ts
		return append(out, row)
	}
	for _, f := range averagedPower {
		a, okA := numutil.Float(t.prev[f])
		b, okB := numutil.Float(row[f])
		if zeroWhenMissing[f] {
			okA, okB = true, true
		}
		if okA && okB {
			t.sums[f] += (a + b) / 2 * dt
			t.spans[f] += dt
		}
	}
	t.prev, t.prevTS = row, ts
	if ts-t.kept >= t.Interval {
		return []map[string]any{t.emit()}
	}
	return nil
}

// Flush returns the pending average, if readings arrived since the last kept one.
func (t *SampleThinner) Flush() map[string]any {
	if t.prev == nil || t.prevTS <= t.kept {
		return nil
	}
	return t.emit()
}

func (t *SampleThinner) emit() map[string]any {
	out := make(map[string]any, len(t.prev))
	for k, v := range t.prev {
		out[k] = v
	}
	for _, f := range averagedPower {
		if t.spans[f] > 0 && (out[f] != nil || zeroWhenMissing[f] && t.sums[f] > 0) {
			out[f] = t.sums[f] / t.spans[f]
		}
	}
	t.kept = t.prevTS
	t.reset()
	return out
}

// ThinnedMonth summarizes one device-month of a thinning run.
type ThinnedMonth struct {
	DeviceSN, Month  string
	Days             int
	Before, After    int
	BytesBefore      int64
	BytesAfter       int64
	MaxDiffWh        float64 // largest daily change of any energy total
	MaxDiffField     string
	Skipped          int // days left alone because a total changed too much
	SkippedMaxDiffWh float64
}

// ThinOptions selects what ThinSamples rewrites.
type ThinOptions struct {
	DeviceSN string
	Until    float64 // only readings before this; the caller keeps recent days whole
	Apply    bool
	Loc      *time.Location
	Progress func(ThinnedMonth)
}

var thinTotals = []string{"input_wh", "output_wh", "solar_wh", "ac_input_wh", "solar_charge_diverted_wh", "transfer_in_wh"}

// thinTolerance is how far a day's rebuilt total may move. Averaging shifts
// energy by at most half an interval at each segment edge.
func thinTolerance(before float64) float64 { return math.Max(20, math.Abs(before)*0.005) }

// ThinSamples condenses old Siseli and EcoFlow readings to one per minute,
// one day per transaction. Each day is rebuilt from its readings before and
// after; a day whose totals would move by more than the tolerance is left
// alone. energy_minutes is not rewritten. Without Apply nothing is written.
func (s *Store) ThinSamples(ctx context.Context, opt ThinOptions) error {
	if opt.Loc == nil {
		opt.Loc = time.UTC
	}
	var devices []string
	if err := s.App.DB().NewQuery("SELECT DISTINCT device_sn FROM samples ORDER BY device_sn").WithContext(ctx).Column(&devices); err != nil {
		return err
	}
	for _, sn := range devices {
		if !ThinnedDevice(sn) || (opt.DeviceSN != "" && sn != opt.DeviceSN) {
			continue
		}
		if err := s.thinDevice(ctx, sn, opt); err != nil {
			return fmt.Errorf("%s: %w", sn, err)
		}
	}
	return nil
}

type thinRow struct {
	ID      string  `db:"id"`
	TS      float64 `db:"ts"`
	Payload string  `db:"payload"`
}

func (s *Store) thinDevice(ctx context.Context, sn string, opt ThinOptions) error {
	cutoff, err := s.EnergyCutoff(sn)
	if err != nil {
		return err
	}
	var bounds struct {
		First *float64 `db:"first"`
	}
	if err := s.App.DB().NewQuery("SELECT min(ts) AS first FROM samples WHERE device_sn={:sn} AND ts>={:cutoff}").
		Bind(dbx.Params{"sn": sn, "cutoff": cutoff}).WithContext(ctx).One(&bounds); err != nil || bounds.First == nil {
		return err
	}
	var month *ThinnedMonth
	report := func() {
		if month != nil && opt.Progress != nil {
			opt.Progress(*month)
		}
	}
	t := time.Unix(int64(math.Max(*bounds.First, cutoff)), 0).In(opt.Loc)
	day := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, opt.Loc)
	for ; float64(day.Unix()) < opt.Until; day = day.AddDate(0, 0, 1) {
		if err := ctx.Err(); err != nil {
			return err
		}
		start, end := float64(day.Unix()), math.Min(float64(day.AddDate(0, 0, 1).Unix()), opt.Until)
		if name := day.Format("2006-01"); month == nil || month.Month != name {
			report()
			month = &ThinnedMonth{DeviceSN: sn, Month: name}
		}
		if err := s.thinDay(ctx, sn, start, end, opt.Apply, month); err != nil {
			return fmt.Errorf("%s: %w", day.Format("2006-01-02"), err)
		}
	}
	report()
	return nil
}

func (s *Store) thinDay(ctx context.Context, sn string, start, end float64, apply bool, month *ThinnedMonth) error {
	var rows []thinRow
	if err := s.query(`SELECT id,ts,payload FROM samples WHERE device_sn={:sn} AND ts>={:start} AND ts<{:end}
 AND json_extract(payload,'$.bucket') IS NULL AND json_extract(payload,'$._energy_kind') IS NULL ORDER BY ts,id`).
		Bind(dbx.Params{"sn": sn, "start": start, "end": end}).All(&rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	month.Days++
	bytesBefore := int64(0)
	thinner := &SampleThinner{SN: sn, Interval: ThinInterval}
	keep := map[string]map[string]any{}
	for _, r := range rows {
		bytesBefore += int64(len(r.Payload))
		var p map[string]any
		if err := json.Unmarshal([]byte(r.Payload), &p); err != nil {
			return err
		}
		p["ts"], p["_thin_id"] = r.TS, r.ID
		for _, k := range thinner.Add(p) {
			keep[k["_thin_id"].(string)] = k
		}
	}
	if last := thinner.Flush(); last != nil {
		keep[last["_thin_id"].(string)] = last
	}
	leave := func() {
		month.Before += len(rows)
		month.After += len(rows)
		month.BytesBefore += bytesBefore
		month.BytesAfter += bytesBefore
	}
	if len(keep) >= len(rows) {
		leave() // already one a minute
		return nil
	}
	updates := map[string]string{}
	bytesAfter := int64(0)
	for id, k := range keep {
		delete(k, "_thin_id")
		b, err := json.Marshal(k)
		if err != nil {
			return err
		}
		updates[id] = string(b)
		bytesAfter += int64(len(b))
	}

	// Check in memory: rebuild the day from the stored readings, then from the
	// same readings with this day's raw ones replaced by the kept ones.
	// Nothing is written unless the check passes and apply is set, so a dry
	// run never takes the write lock from a running server.
	input, err := s.energyInputRows(sn, start, end)
	if err != nil {
		return err
	}
	thinned := make([]map[string]any, 0, len(input))
	for _, r := range input {
		ts := numutil.FloatFrom(r, "ts")
		if ts >= start && ts < end && r["bucket"] == nil && r["_energy_kind"] == nil {
			continue
		}
		thinned = append(thinned, r)
	}
	for _, k := range keep {
		thinned = append(thinned, k)
	}
	before := dayTotals(energyMinutesFromRows(sn, start, end, input))
	after := dayTotals(energyMinutesFromRows(sn, start, end, thinned))
	diff, field, skip := 0.0, "", false
	for _, f := range thinTotals {
		d := math.Abs(after[f] - before[f])
		if d > diff {
			diff, field = d, f
		}
		if d > thinTolerance(before[f]) {
			skip = true
		}
	}
	if skip {
		month.Skipped++
		month.SkippedMaxDiffWh = math.Max(month.SkippedMaxDiffWh, diff)
		leave()
		return nil
	}
	if apply {
		if err := s.thinWrite(ctx, rows, updates); err != nil {
			return err
		}
	}
	month.Before += len(rows)
	month.After += len(keep)
	month.BytesBefore += bytesBefore
	month.BytesAfter += bytesAfter
	if diff > month.MaxDiffWh {
		month.MaxDiffWh, month.MaxDiffField = diff, field
	}
	return nil
}

// thinWrite replaces one day's readings in a single short transaction that
// only writes, so it waits for the server's lock instead of failing.
func (s *Store) thinWrite(ctx context.Context, rows []thinRow, updates map[string]string) error {
	return s.App.RunInTransaction(func(app core.App) error {
		tx := &Store{App: app, ctx: ctx}
		var drop []any
		flush := func() error {
			if len(drop) == 0 {
				return nil
			}
			_, err := app.DB().Delete("samples", dbx.In("id", drop...)).WithContext(ctx).Execute()
			drop = drop[:0]
			return err
		}
		for _, r := range rows {
			p, ok := updates[r.ID]
			if ok {
				if _, err := tx.query("UPDATE samples SET payload={:p} WHERE id={:id}").Bind(dbx.Params{"p": p, "id": r.ID}).Execute(); err != nil {
					return err
				}
				continue
			}
			if drop = append(drop, r.ID); len(drop) == 500 {
				if err := flush(); err != nil {
					return err
				}
			}
		}
		return flush()
	})
}

func dayTotals(minutes []map[string]any) map[string]float64 {
	out := map[string]float64{}
	for _, m := range minutes {
		for _, f := range thinTotals {
			out[f] += numutil.FloatFrom(m, f)
		}
	}
	return out
}
