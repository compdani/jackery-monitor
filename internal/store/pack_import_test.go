package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

// Importing over rows written by the first importer replaces them. The pack
// table must not keep counting the replaced duplicate.
func TestPackMinutesImportReplacingOldArchivalRows(t *testing.T) {
	s := predictionStore(t)
	path := filepath.Join(t.TempDir(), "legacy.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE battery_packs(ts INTEGER,parent_sn TEXT,pack_sn TEXT,soc_pct REAL);
 INSERT INTO battery_packs VALUES (1794700810,'SN','a',20),(1794700810,'SN','b',80)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for pack, rb := range map[string]float64{"a": 20, "b": 80} {
		if err := s.Put("battery_packs", "legacy:battery_packs:"+pack, "SN", map[string]any{"ts": 1794700810.0, "parent_sn": "SN", "pack_sn": pack, "packs": []any{map[string]any{"rb": rb}}}); err != nil {
			t.Fatal(err)
		}
	}
	finishPacks(t, s, "SN") // already materialized before the re-import
	for i := 0; i < 2; i++ {
		if _, err := s.ImportHistory(context.Background(), path, HistoryImportOptions{}); err != nil {
			t.Fatal(err)
		}
		rows, err := s.packSOCSnapshots("SN", 0, 1794701000)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].Sum != 100 || rows[0].Count != 2 {
			t.Fatalf("import %d: %+v", i, rows)
		}
	}
}
