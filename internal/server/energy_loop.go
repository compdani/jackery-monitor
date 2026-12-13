package server

import (
	"context"
	"errors"
	"github.com/compdani/jackery-monitor/internal/store"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// EnergyLoop owns rollup/stat warming independently of live polling and HTTP
// clients. It starts after serving and follows the application's cancellation.
func (s *Server) EnergyLoop(ctx context.Context) {
	for {
		rows, err := s.Store.List("devices", "", 0, 0)
		if err != nil {
			s.Store.App.Logger().Error("energy devices", "error", err)
		}
		for _, row := range rows {
			if ctx.Err() != nil {
				return
			}
			d, _ := row["device"].(map[string]any)
			sn := str(d, "device_sn")
			if sn == "" {
				continue
			}
			// Keep the Live chart warm, so status has history on the first read.
			s.liveHistory(sn)
			path := "/api/energy/totals?" + url.Values{"device_sn": {sn}}.Encode()
			req, _ := http.NewRequestWithContext(ctx, "GET", path, nil)
			response := &energyResponse{header: make(http.Header)}
			for {
				s.energyRead(response, req)
				if response.status != 202 || ctx.Err() != nil {
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
				response = &energyResponse{header: make(http.Header)}
			}
			if response.status != 200 {
				s.Store.App.Logger().Error("energy totals", "device", sn, "status", response.status)
			}
			// One day per pass keeps the writer free for live readings.
			if _, err := s.Store.WithContext(ctx).RefreshEnergyRollups(sn); err != nil && ctx.Err() == nil {
				s.Store.App.Logger().Error("energy refresh", "device", sn, "error", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// PackMinutesLoop backfills pack_minutes apart from EnergyLoop, so a long
// backfill never delays totals. Devices added later are picked up each minute.
func (s *Server) PackMinutesLoop(ctx context.Context) {
	st := s.Store.WithContext(ctx)
	serials, err := st.PackSerials()
	if err != nil && ctx.Err() == nil {
		s.Store.App.Logger().Error("pack devices", "error", err)
	}
	for {
		rows, err := st.List("devices", "", 0, 0)
		if err != nil && ctx.Err() == nil {
			s.Store.App.Logger().Error("pack devices", "error", err)
		}
		for _, row := range rows {
			d, _ := row["device"].(map[string]any)
			serials = append(serials, str(d, "device_sn"))
		}
		slices.Sort(serials)
		serials = slices.Compact(serials)
		for _, sn := range serials {
			if sn == "" {
				continue
			}
			for {
				err := st.EnsurePackMinutes(sn)
				if err == nil || ctx.Err() != nil {
					break
				}
				if !errors.Is(err, store.ErrEnergyBuilding) {
					s.Store.App.Logger().Error("pack backfill", "device", sn, "error", err)
					break
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(50 * time.Millisecond):
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}
