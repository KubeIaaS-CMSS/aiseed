package inferencecatalog

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"sort"
	"testing"
	"testing/fstest"
	"time"
)

// stablePackageFixture is a self-contained schema-3 catalog package whose
// files are literal bytes so its Go-1.26-era canonical archive digest never
// drifts when shared test helpers evolve.
func stablePackageFixture() fstest.MapFS {
	return fstest.MapFS{
		"manifest.yaml": {Data: []byte("schema_version: 3\npublished_at: 2026-12-01T00:00:00Z\nmodels: 1\nspecs: 1\n")},
		"models/org/stable/model.yaml": {Data: []byte(`model_id: org/stable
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
`)},
		"models/org/stable/README.en.md":    {Data: []byte("# Stable Demo\n")},
		"models/org/stable/README.zh-CN.md": {Data: []byte("# 稳定示例\n")},
		"models/org/stable/assets/serve.py": {Data: []byte("print('ready')\n")},
	}
}

// TestPackageDigestIsToolchainIndependent is the GWKS-1306 regression:
// Go 1.27 changed compress/flate output bytes for identical tar input, which
// broke startup verification of historical Go 1.26 catalog packages on disk.
// Both the uncompressed canonical PAX tar and the packed .tar.gz archive must
// keep exact pinned SHA-256 digests across Go toolchains, while any single-byte
// tamper must change the digest.
func TestPackageDigestIsToolchainIndependent(t *testing.T) {
	const (
		// Pinned SHA-256 of the uncompressed canonical PAX tar stream.
		wantTarSHA = "563d0f2b91f57e1373e7ebc41de2b9d65a0d18b00cb3dbc43c672df660f0fc18"
		// Pinned SHA-256 of the Go 1.26.12 stdlib compress/gzip .tar.gz stream.
		wantDigest = "2e084c620a19b71ee26070bec3d83c5bb43258980c06b26eaf222dbf4351e396"
	)

	fixture := stablePackageFixture()
	if gotTar := canonicalTarSHA(t, fixture); gotTar != wantTarSHA {
		t.Fatalf("canonical PAX tar sha256 = %s, want %s", gotTar, wantTarSHA)
	}

	var packed bytes.Buffer
	if err := PackPackage(&packed, fixture); err != nil {
		t.Fatal(err)
	}
	packedSum := sha256.Sum256(packed.Bytes())
	packedHex := hex.EncodeToString(packedSum[:])
	if packedHex != wantDigest {
		t.Fatalf("PackPackage sha256 = %s (%d bytes), want %s", packedHex, packed.Len(), wantDigest)
	}

	gotDigest, err := PackageDigest(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if gotDigest != wantDigest {
		t.Fatalf("PackageDigest = %s, want %s", gotDigest, wantDigest)
	}

	// Unpacking and re-digesting must preserve the exact pinned digest.
	archive, err := ReadPackageArchive(bytes.NewReader(packed.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	roundTripDigest, err := PackageDigest(archive.FS)
	if err != nil || roundTripDigest != wantDigest {
		t.Fatalf("round-trip PackageDigest = %s (%v), want %s", roundTripDigest, err, wantDigest)
	}

	// Tampering any single byte of a valid file must change the digest.
	tampered := stablePackageFixture()
	tampered["models/org/stable/README.en.md"] = &fstest.MapFile{Data: []byte("# Stable Demo!\n")}
	tamperedDigest, err := PackageDigest(tampered)
	if err != nil {
		t.Fatal(err)
	}
	if tamperedDigest == wantDigest {
		t.Fatal("single-byte tamper produced the same package digest")
	}
}

func canonicalTarSHA(t *testing.T, fsys fs.FS) string {
	t.Helper()
	var names []string
	if err := fs.WalkDir(fsys, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." || entry.IsDir() {
			return err
		}
		names = append(names, name)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	sort.Strings(names)
	hash := sha256.New()
	tw := tar.NewWriter(hash)
	for _, name := range names {
		data, err := fs.ReadFile(fsys, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o644, Size: int64(len(data)),
			ModTime: time.Unix(0, 0).UTC(), Typeflag: tar.TypeReg, Format: tar.FormatPAX,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(hash.Sum(nil))
}
