package server

import (
	"testing"
)

func TestDeviceSettingsHelpers(t *testing.T) {
	s, _ := testServer(t)

	// Missing doc returns nil entry, no by_device wrapper.
	if got, err := deviceSetting(s.Store, "smart_charge", "SN1"); err != nil || got != nil {
		t.Fatalf("missing deviceSetting = (%v, %v), want (nil, nil)", got, err)
	}
	if by, legacy, hasBy, err := deviceSettings(s.Store, "smart_charge"); err != nil || hasBy || by != nil || legacy != nil {
		t.Fatalf("missing deviceSettings = (%v, %v, %v, %v)", by, legacy, hasBy, err)
	}

	// Legacy flat doc is returned as fallback on read and preserved under __legacy__ on write.
	if err := s.Store.Put("settings", "smart_charge", "", map[string]any{"mode": "test", "max_charge_w": 1000}); err != nil {
		t.Fatal(err)
	}
	got, err := deviceSetting(s.Store, "smart_charge", "SN1")
	if err != nil || got["mode"] != "test" {
		t.Fatalf("legacy deviceSetting = (%v, %v)", got, err)
	}

	if _, err := updateDeviceSetting(s.Store, "smart_charge", "SN1", func(cur map[string]any) (any, error) {
		if cur != nil {
			t.Fatalf("expected nil cur during legacy migration, got %v", cur)
		}
		return map[string]any{"mode": "active"}, nil
	}); err != nil {
		t.Fatal(err)
	}

	by, legacy, hasBy, err := deviceSettings(s.Store, "smart_charge")
	if err != nil || !hasBy || legacy != nil {
		t.Fatalf("migrated deviceSettings = (%v, %v, %v, %v)", by, legacy, hasBy, err)
	}
	if orig, ok := by[legacyDeviceKey].(map[string]any); !ok || orig["mode"] != "test" {
		t.Fatalf("expected __legacy__ preserved, got %v", by)
	}
	if sn1, err := deviceSetting(s.Store, "smart_charge", "SN1"); err != nil || sn1["mode"] != "active" {
		t.Fatalf("SN1 after update = (%v, %v)", sn1, err)
	}
	if sn2, err := deviceSetting(s.Store, "smart_charge", "SN2"); err != nil || sn2 != nil {
		t.Fatalf("SN2 after update = (%v, %v), want (nil, nil)", sn2, err)
	}
}
