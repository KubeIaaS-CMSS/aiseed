package store

import (
	"errors"
	"path/filepath"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
	"aiseed.ai/aiseed/internal/server/bus"
)

func TestSetAPIKeyAdmission(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "test.db")+"?mode=memory&cache=shared", bus.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	full, err := st.CreateAPIKey("test-key", 0)
	if err != nil {
		t.Fatal(err)
	}
	prefix := auth.PrefixOf(full)

	// Set limits.
	if err := st.SetAPIKeyAdmission(prefix, 10, 60); err != nil {
		t.Fatalf("SetAPIKeyAdmission: %v", err)
	}

	// Verify by resolving the key.
	identity, ok := st.ResolveAPIKey(full)
	if !ok {
		t.Fatal("ResolveAPIKey failed")
	}
	if identity.MaxConcurrent != 10 {
		t.Errorf("MaxConcurrent = %d, want 10", identity.MaxConcurrent)
	}
	if identity.MaxRPM != 60 {
		t.Errorf("MaxRPM = %d, want 60", identity.MaxRPM)
	}

	// Clear limits.
	if err := st.SetAPIKeyAdmission(prefix, 0, 0); err != nil {
		t.Fatalf("SetAPIKeyAdmission clear: %v", err)
	}
	identity, ok = st.ResolveAPIKey(full)
	if !ok {
		t.Fatal("ResolveAPIKey failed after clear")
	}
	if identity.MaxConcurrent != 0 || identity.MaxRPM != 0 {
		t.Errorf("after clear: MaxConcurrent=%d MaxRPM=%d, want 0 0", identity.MaxConcurrent, identity.MaxRPM)
	}

	// Negative values are rejected.
	if err := st.SetAPIKeyAdmission(prefix, -1, 0); !errors.Is(err, ErrAPIKeyAdmissionInvalid) {
		t.Errorf("negative concurrent: err=%v, want ErrAPIKeyAdmissionInvalid", err)
	}
	if err := st.SetAPIKeyAdmission(prefix, 0, -1); !errors.Is(err, ErrAPIKeyAdmissionInvalid) {
		t.Errorf("negative rpm: err=%v, want ErrAPIKeyAdmissionInvalid", err)
	}

	// A missing key is reported rather than silently succeeding.
	if err := st.SetAPIKeyAdmission("missing", 1, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing key: err=%v, want ErrNotFound", err)
	}
}
