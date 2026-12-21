package packages

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func packageRootFixture(t *testing.T) (*os.Root, string) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "packages")
	if err := os.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := root.Close(); err != nil {
			t.Error(err)
		}
	})
	return root, name
}

func packageRootStage(t *testing.T, root *os.Root) string {
	t.Helper()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".package-") {
			return entry.Name()
		}
	}
	return ""
}
