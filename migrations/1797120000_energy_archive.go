package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// energy_hours and energy_daily permanently summarize months whose minute and
// raw detail may be deleted. Rows are written once, by Store.ArchiveMonth.
func init() {
	m.Register(func(app core.App) error {
		totals := []string{"input_wh", "output_wh", "solar_wh", "ac_input_wh", "solar_charge_diverted_wh", "transfer_in_wh",
			"solar_coverage_s", "minutes", "peak_solar_w", "peak_output_w", "min_soc", "max_soc"}

		hours := core.NewBaseCollection("energy_hours")
		hours.Fields.Add(&core.TextField{Name: "device_sn", Required: true}, &core.NumberField{Name: "ts"})
		// Each *_n counts the minutes behind an average, so 0 means "not reported".
		for _, name := range append(totals, "high_output_wh", "high_output_minutes",
			"input_w", "input_w_n", "output_w", "output_w_n", "solar_w", "solar_w_n", "ac_input_w", "ac_input_w_n",
			"soc", "soc_n", "system_soc", "system_soc_n") {
			hours.Fields.Add(&core.NumberField{Name: name})
		}
		hours.AddIndex("idx_energy_hours_device_ts", true, "device_sn, ts", "")
		if err := app.Save(hours); err != nil {
			return err
		}

		daily := core.NewBaseCollection("energy_daily")
		daily.Fields.Add(
			&core.TextField{Name: "device_sn", Required: true}, &core.TextField{Name: "date", Required: true},
			&core.NumberField{Name: "day_start"}, &core.TextField{Name: "timezone"})
		for _, name := range totals {
			daily.Fields.Add(&core.NumberField{Name: name})
		}
		for _, name := range []string{"avg_soc", "min_system_soc", "max_system_soc", "min_battery_temp_c", "max_battery_temp_c"} {
			daily.Fields.Add(&core.NumberField{Name: name})
		}
		for _, name := range []string{"has_soc", "has_system_soc", "has_battery_temp"} {
			daily.Fields.Add(&core.BoolField{Name: name})
		}
		daily.Fields.Add(&core.JSONField{Name: "error_codes"}, &core.NumberField{Name: "high_output_min_w"},
			&core.NumberField{Name: "archived_at"}, &core.NumberField{Name: "version"})
		// Not (device_sn, date): moving to a timezone further west can give two
		// partial days the same local date.
		daily.AddIndex("idx_energy_daily_device_start", true, "device_sn, day_start", "")
		return app.Save(daily)
	}, func(app core.App) error {
		for _, name := range []string{"energy_daily", "energy_hours"} {
			c, err := app.FindCollectionByNameOrId(name)
			if err != nil {
				return err
			}
			if err := app.Delete(c); err != nil {
				return err
			}
		}
		return nil
	})
}
