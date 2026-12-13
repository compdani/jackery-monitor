package server

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
)

// ArchiveRun selects what ArchiveEnergy covers.
type ArchiveRun struct {
	DeviceSN string         // "" for every device
	Loc      *time.Location // nil for the configured timezone
	Apply    bool           // false only computes and verifies
	// Progress is called after each verified month.
	Progress func(store.ArchivedMonth)
}

// ArchiveEnergy summarizes every month older than the one before now's. It
// never deletes detail.
func (s *Server) ArchiveEnergy(ctx context.Context, now time.Time, run ArchiveRun) error {
	loc := run.Loc
	if loc == nil {
		// Unlike charts, never fall back to UTC: the day boundaries are permanent.
		if _, _, err := s.savedLocation(); err != nil {
			return err
		}
		var ok bool
		if loc, ok = s.energyZone(); !ok {
			return errors.New("no timezone is configured; set the location in Settings first")
		}
	}
	st := s.Store.WithContext(ctx)
	serials, err := st.EnergySerials()
	if err != nil {
		return err
	}
	if run.DeviceSN != "" {
		serials = []string{run.DeviceSN}
	}
	limit := store.ArchiveLimit(now, loc)
	for _, sn := range serials {
		main, pack, _, err := s.capacityHints(sn)
		if err != nil {
			return err
		}
		opt := store.ArchiveOptions{Loc: loc, MainWh: main, PackWh: pack, HighOutputW: s.teslaDetectMinW(), DryRun: !run.Apply}
		opt.BeforeCutoff = func(tx *store.Store, from, to float64) error {
			if err := saveChargeOutput(tx, sn, from, to, opt.HighOutputW); err != nil {
				return err
			}
			return tx.SaveSunriseSOC(sn, from, to, main, pack)
		}
		for after := 0.0; ; {
			from, to, ok, err := st.NextArchiveMonth(sn, after, limit)
			if err != nil {
				return err
			}
			if !ok {
				break
			}
			month, err := st.ArchiveMonth(sn, from, to, opt)
			if err != nil {
				return err
			}
			after = month.To
			if run.Progress != nil {
				run.Progress(*month)
			}
		}
	}
	return nil
}

// chargeOutput is one battery's output over part of a charge entry, saved
// before the minutes it came from are archived.
type chargeOutput struct {
	DeviceSN string  `json:"device_sn"`
	From     float64 `json:"from"`
	To       float64 `json:"to"`
	OutputWH float64 `json:"output_wh"`
	Minutes  int     `json:"minutes"`
}

// canDetect reports whether sn counts when an entry's battery isn't known.
// Siseli inverters only feed the Explorer, so they would count twice.
func canDetect(sn string) bool { return !strings.HasPrefix(sn, "siseli:") }

// measuredOutput reads sn's output over [from, to): all of it when the car's
// battery is known, otherwise only minutes of at least minW.
func measuredOutput(st *store.Store, known bool, sn string, from, to, minW float64) (float64, int, error) {
	if known {
		p, err := st.EnergyPeriod(sn, from, to)
		return p.OutputWH, int(p.Minutes), err
	}
	return st.HighOutputEnergy(sn, from, to, minW)
}

func saveChargeOutput(tx *store.Store, sn string, from, to, minW float64) error {
	rows, err := tx.List(chargeEntries, "", 0, 0)
	if err != nil {
		return err
	}
	for _, row := range rows {
		var e chargeEntry
		if fromMap(row, &e) != nil || e.ID == "" {
			continue
		}
		a, b := max(from, e.StartTS), min(to, e.EndTS)
		if b <= a || (e.SourceSN != sn && (e.SourceSN != "" || !canDetect(sn))) {
			continue
		}
		wh, minutes, err := measuredOutput(tx, e.SourceSN != "", sn, a, b, minW)
		if err != nil {
			return err
		}
		e.Archived = append(e.Archived, chargeOutput{DeviceSN: sn, From: a, To: b, OutputWH: wh, Minutes: minutes})
		row["archived"] = e.Archived
		if err := tx.Put(chargeEntries, e.ID, e.SourceSN, row); err != nil {
			return err
		}
	}
	return nil
}

// entryOutput is sn's output during e's [from, to), using saved values for the
// archived parts they cover.
func (s *Server) entryOutput(e chargeEntry, sn string, from, to, minW float64) (float64, int, error) {
	total, count := 0.0, 0
	measure := func(a, b float64) error {
		if b <= a {
			return nil
		}
		wh, minutes, err := measuredOutput(s.Store, e.SourceSN != "", sn, a, b, minW)
		total, count = total+wh, count+minutes
		return err
	}
	// Months are archived oldest first, so saved parts are in order.
	for _, part := range e.Archived {
		if part.DeviceSN != sn || part.From < from || part.To > to {
			continue
		}
		if err := measure(from, part.From); err != nil {
			return 0, 0, err
		}
		total, count = total+part.OutputWH, count+part.Minutes
		from = part.To
	}
	err := measure(from, to)
	return total, count, err
}

// sunriseSOC is the battery % at a decision's sunrise: the value saved when
// its month was archived, or the nearest reading.
func (s *Server) sunriseSOC(sn string, d map[string]any, main, pack float64) (*float64, error) {
	key := store.SunriseSOCKey
	if main > 0 && pack > 0 {
		key = store.SunriseSystemSOCKey
	}
	if v, ok := d[key].(float64); ok {
		return &v, nil
	}
	return s.Store.SystemSOCAt(sn, num.FloatFrom(d, "sunrise_ts"), main, pack)
}
