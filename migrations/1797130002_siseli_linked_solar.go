package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// A Siseli inverter's half-hours with portal production dropped the PV of
// its linked EcoFlow. Rebuild Siseli minutes so the EcoFlow's share is added
// back. Archived months keep their summaries.
func init() {
	m.Register(func(app core.App) error {
		if _, err := app.FindCollectionByNameOrId("settings"); err != nil {
			return nil
		}
		_, err := app.DB().NewQuery("DELETE FROM settings WHERE key LIKE 'energy_ready:siseli:%'").Execute()
		return err
	}, nil)
}
