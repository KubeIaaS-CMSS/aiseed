package packages

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestHistoricalGo126PackageLoadsPacksReplicatesAndRejectsTampering is the
// GWKS-1306 regression: a catalog-packages/<digest>/ directory persisted on
// disk by a Go 1.26 server must remain readable, packable, and replicable
// across Go toolchain upgrades (e.g. Go 1.27+), while any real tampering of
// on-disk files must still be rejected.
func TestHistoricalGo126PackageLoadsPacksReplicatesAndRejectsTampering(t *testing.T) {
	// Exact Go 1.26.12 canonical digest for the files written below.
	const historicalDigest = "2e084c620a19b71ee26070bec3d83c5bb43258980c06b26eaf222dbf4351e396"

	files := map[string][]byte{
		"manifest.yaml": []byte("schema_version: 3\npublished_at: 2026-12-01T00:00:00Z\nmodels: 1\nspecs: 1\n"),
		"models/org/stable/model.yaml": []byte(`model_id: org/stable
display_title: Stable Demo
release_date: "2026-12-01"
readme_zh_cn: README.zh-CN.md
readme_en: README.en.md
specs:
  - name: bf16-balanced
    display_name_zh_cn: Ada 及以上 · BF16
    display_name_en: Ada+ · BF16
    scenario: balanced
    engine: vllm
    image: vllm/vllm-openai:v0.10.0
    weights:
      quantization: bf16
      sources:
        - huggingface: org/stable
    weight_bytes: 16000000000
    gpus:
      vendor: nvidia
      cc: ">=8.9"
    assets:
      - file: assets/serve.py
        sha256: e13cdff7de4a58aa927d0812d424a163af37d0619bebb12c0e68f042cd02a511
        unpack_to: /opt/aiseed/serve.py
`),
		"models/org/stable/README.en.md":    []byte("# Stable Demo\n"),
		"models/org/stable/README.zh-CN.md": []byte("# 稳定示例\n"),
		"models/org/stable/assets/serve.py": []byte("print('ready')\n"),
	}

	writeHistoricalDir := func(t *testing.T) (*Store, string) {
		t.Helper()
		storeRoot := filepath.Join(t.TempDir(), "catalog-packages")
		pkgDir := filepath.Join(storeRoot, historicalDigest)
		for rel, data := range files {
			target := filepath.Join(pkgDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(target, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		st, err := New(storeRoot)
		if err != nil {
			t.Fatal(err)
		}
		return st, storeRoot
	}

	t.Run("unmodified-load-pack-and-replicate", func(t *testing.T) {
		sourceStore, storeRoot := writeHistoricalDir(t)

		pkg, err := sourceStore.LoadContext(t.Context(), historicalDigest)
		if err != nil {
			t.Fatalf("LoadContext failed on unmodified historical package: %v", err)
		}
		if pkg.Manifest.SchemaVersion != 3 || len(pkg.Catalog.Models) != 1 || pkg.Catalog.Models[0].ModelID != "org/stable" {
			t.Fatalf("unexpected projection: %+v", pkg)
		}

		var archive bytes.Buffer
		if err := sourceStore.PackContext(t.Context(), historicalDigest, &archive); err != nil {
			t.Fatalf("PackContext failed on unmodified historical package: %v", err)
		}
		sum := sha256.Sum256(archive.Bytes())
		if got := hex.EncodeToString(sum[:]); got != historicalDigest {
			t.Fatalf("packed archive sha256 = %s, want %s", got, historicalDigest)
		}

		root, err := os.OpenRoot(storeRoot)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if _, err := LoadRootContext(t.Context(), root, historicalDigest); err != nil {
			t.Fatalf("LoadRootContext failed on unmodified historical package: %v", err)
		}

		// Peer receives the packed archive and installs it under the exact same digest.
		peerStore, err := New(filepath.Join(t.TempDir(), "catalog-packages"))
		if err != nil {
			t.Fatal(err)
		}
		installed, created, err := peerStore.PutArchive(bytes.NewReader(archive.Bytes()))
		if err != nil || !created || installed != historicalDigest {
			t.Fatalf("peer PutArchive = (%s, %v, %v), want (%s, true, nil)", installed, created, err, historicalDigest)
		}
		if _, err := peerStore.Load(historicalDigest); err != nil {
			t.Fatalf("peer Load failed: %v", err)
		}
	})

	tamperCases := []struct {
		name   string
		mutate func(t *testing.T, pkgDir string)
		want   string
	}{
		{
			name: "tampered-readme",
			mutate: func(t *testing.T, pkgDir string) {
				if err := os.WriteFile(filepath.Join(pkgDir, "models/org/stable/README.en.md"), []byte("# Stable Demo!\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "content digest is",
		},
		{
			name: "tampered-asset",
			mutate: func(t *testing.T, pkgDir string) {
				if err := os.WriteFile(filepath.Join(pkgDir, "models/org/stable/assets/serve.py"), []byte("print('pwned')\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "SHA-256 mismatch",
		},
		{
			name: "tampered-model-yaml",
			mutate: func(t *testing.T, pkgDir string) {
				path := filepath.Join(pkgDir, "models/org/stable/model.yaml")
				raw, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				updated := bytes.Replace(raw, []byte("Stable Demo"), []byte("Tampered Demo"), 1)
				if err := os.WriteFile(path, updated, 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "content digest is",
		},
		{
			name: "unexpected-extra-file",
			mutate: func(t *testing.T, pkgDir string) {
				if err := os.WriteFile(filepath.Join(pkgDir, "models/org/stable/extra.txt"), []byte("stray\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
			want: "unexpected model file",
		},
	}

	for _, tc := range tamperCases {
		t.Run(tc.name, func(t *testing.T) {
			st, storeRoot := writeHistoricalDir(t)
			tc.mutate(t, filepath.Join(storeRoot, historicalDigest))

			if _, err := st.LoadContext(t.Context(), historicalDigest); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadContext error = %v, want substring %q", err, tc.want)
			}
			if err := st.PackContext(t.Context(), historicalDigest, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("PackContext error = %v, want substring %q", err, tc.want)
			}
			root, err := os.OpenRoot(storeRoot)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if _, err := LoadRootContext(t.Context(), root, historicalDigest); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadRootContext error = %v, want substring %q", err, tc.want)
			}
		})
	}
}
