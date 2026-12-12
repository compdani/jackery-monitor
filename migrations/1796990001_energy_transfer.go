package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// transfer_in_wh is energy a device received from another battery in the
// fleet (JJN feeding an Explorer). It is neither solar nor grid.
func init() {
	m.Register(func(app core.App) error {
		c, err := app.FindCollectionByNameOrId("energy_minutes")
		if err != nil {
			return err
		}
		c.Fields.Add(&core.NumberField{Name: "transfer_in_wh"})
		return app.Save(c)
	}, func(app core.App) error {
		c, err := app.FindCollectionByNameOrId("energy_minutes")
		if err != nil {
			return err
		}
		c.Fields.RemoveByName("transfer_in_wh")
		return app.Save(c)
	})
}
