package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// A Siseli inverter's charged energy is its solar production. Earlier
// rollups stored integrated solar+grid input power there, which counted PV
// that passed straight through to the load. Archived rows are corrected too,
// since their readings may no longer exist to rebuild from.
func init() {
	m.Register(func(app core.App) error {
		for _, table := range []string{"energy_minutes", "energy_hours", "energy_daily"} {
			if _, err := app.FindCollectionByNameOrId(table); err != nil {
				continue
			}
			if _, err := app.DB().NewQuery("UPDATE " + table + " SET input_wh=solar_wh WHERE device_sn LIKE 'siseli:%'").Execute(); err != nil {
				return err
			}
		}
		return nil
	}, nil)
}
