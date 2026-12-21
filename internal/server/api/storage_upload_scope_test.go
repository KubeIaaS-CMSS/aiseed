package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"aiseed.ai/aiseed/internal/server/store"
)

// Upload can replace existing files or an extracted directory. Its scope
// must cover that destructive capability before the body or agent is touched.
func TestStorageUploadRequiresIrreversibleTokenPermission(t *testing.T) {
	for _, scope := range []string{store.PlatformTokenReversibleWrite, store.PlatformTokenAllWrite, store.PlatformTokenWrite} {
		for _, query := range []string{"", "&overwrite=true", "&overwrite=1", "&overwrite=TRUE", "&extract=tar.gz&overwrite=true"} {
			t.Run(scope+query, func(t *testing.T) {
				rig := newStorageFilesRig(t)
				mint := rig.do(rig.admin, http.MethodPost, "/api/v1/platform-tokens", strings.NewReader(`{"name":"upload-scope","scope":"`+scope+`"}`))
				var token struct {
					Token string `json:"token"`
				}
				if err := json.Unmarshal(mint.Body.Bytes(), &token); err != nil || mint.Code != http.StatusCreated || token.Token == "" {
					t.Fatalf("mint: HTTP %d %s (%v)", mint.Code, mint.Body, err)
				}
				body := &touchedBody{Reader: strings.NewReader("payload")}
				rec := rig.do(token.Token, http.MethodPut, rig.url(rig.shared, "/upload?path=files/upload-scope"+query), body)
				if scope == store.PlatformTokenReversibleWrite {
					expectError(t, rec, http.StatusForbidden, ErrorPlatformTokenReadOnly)
					if rec.Code != http.StatusForbidden || body.wasRead() || rig.streams.opened() != 0 || rig.callCount() != 0 {
						t.Fatalf("restricted upload: HTTP %d %s read=%t streams=%d calls=%d", rec.Code, rec.Body, body.wasRead(), rig.streams.opened(), rig.callCount())
					}
					return
				}
				if rec.Code != http.StatusOK || !body.wasRead() || rig.streams.opened() != 1 {
					t.Fatalf("authorized upload: HTTP %d %s read=%t streams=%d", rec.Code, rec.Body, body.wasRead(), rig.streams.opened())
				}
				_, header := rig.streams.lastHeader(t)
				if header.Overwrite != strings.Contains(query, "overwrite=") || header.Rel != "files/upload-scope" {
					t.Fatalf("upload target changed: %+v", header)
				}
			})
		}
	}
}
