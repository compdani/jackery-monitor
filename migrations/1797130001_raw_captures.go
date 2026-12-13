package migrations

import (
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// raw_captures holds device messages recorded on request for offline
// analysis. It is empty unless raw recording is switched on in Settings.
func init() {
	m.Register(func(app core.App) error {
		c := core.NewBaseCollection("raw_captures")
		c.Fields.Add(&core.TextField{Name: "device_sn"}, &core.NumberField{Name: "ts"},
			&core.TextField{Name: "source"}, &core.TextField{Name: "kind"},
			&core.JSONField{Name: "payload"}, &core.NumberField{Name: "bytes"})
		c.AddIndex("idx_raw_captures_ts", false, "ts", "")
		return app.Save(c)
	}, func(app core.App) error {
		c, err := app.FindCollectionByNameOrId("raw_captures")
		if err != nil {
			return err
		}
		return app.Delete(c)
	})
}
