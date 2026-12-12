package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

func init() {
	m.Register(func(app core.App) error {
		c := core.NewBaseCollection("pack_minutes")
		c.Fields.Add(&core.TextField{Name: "device_sn", Required: true})
		for _, name := range []string{"minute", "ts", "soc_sum", "pack_count"} {
			c.Fields.Add(&core.NumberField{Name: name})
		}
		c.AddIndex("idx_pack_minutes_device_minute", true, "device_sn, minute", "")
		c.AddIndex("idx_pack_minutes_device_ts", false, "device_sn, ts", "")
		return app.Save(c)
	}, func(app core.App) error {
		c, err := app.FindCollectionByNameOrId("pack_minutes")
		if err != nil {
			return err
		}
		return app.Delete(c)
	})
}
