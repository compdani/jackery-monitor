package migrations

import (
	m "github.com/pocketbase/pocketbase/migrations"

	"github.com/pocketbase/pocketbase/core"
)

// Superseded by 1797130003: this first version deleted the Siseli ready
// markers, which made every reader decode raw readings while the minutes
// were rebuilt.
func init() {
	m.Register(func(app core.App) error { return nil }, nil)
}
