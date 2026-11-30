package store

import (
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/server/bus"
)

// A settings change from the API commits the row and emits one local hint.
func TestSetBusinessSettingCommitsAndHintsEachWrite(t *testing.T) {
	events := bus.New()
	st, err := Open(filepath.Join(t.TempDir(), "settings.db"), events)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	key := SettingKey("test.business.setting")
	// Opening the store seeds defaults; count hints from here.
	seeded := events.Generation("setting")

	if err := st.SetBusinessSetting(t.Context(), "", `"x"`); err == nil {
		t.Fatal("empty key accepted")
	}
	for revision, value := range []string{`"first"`, `"second"`} {
		if err := st.SetBusinessSetting(t.Context(), key, value); err != nil {
			t.Fatal(err)
		}
		if got := st.GetSetting(key); got != value {
			t.Fatalf("value=%q want %q", got, value)
		}
		if hints := events.Generation("setting") - seeded; hints != uint64(revision+1) {
			t.Fatalf("local hints=%d after %d committed writes", hints, revision+1)
		}
	}
}
