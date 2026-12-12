package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// tesla_charge_entries are user-entered Tesla charging totals over a period
// (the {key, device_sn, ts, payload} shape; device_sn is the source battery,
// ts the period start).
func init() {
	m.Register(func(app core.App) error {
		c := core.NewBaseCollection("tesla_charge_entries")
		c.Fields.Add(&core.TextField{Name: "key", Required: true}, &core.TextField{Name: "device_sn"}, &core.NumberField{Name: "ts"}, &core.JSONField{Name: "payload", MaxSize: 1 << 16})
		c.AddIndex("idx_tesla_charge_entries_key", true, "key", "")
		c.AddIndex("idx_tesla_charge_entries_device_ts", false, "device_sn, ts", "")
		return app.Save(c)
	}, func(app core.App) error {
		c, err := app.FindCollectionByNameOrId("tesla_charge_entries")
		if err != nil {
			return err
		}
		return app.Delete(c)
	})
}
