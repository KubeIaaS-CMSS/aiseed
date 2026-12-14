//go:build !linux

package packages

import (
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestPackageRootContextUnsupportedPublicationLeavesNoFiles(t *testing.T) {
	root, _ := packageRootFixture(t)
	digest, published, err := PutRootContext(t.Context(), root, manyModelPackageFixture(t, 2))
	if err == nil || !strings.Contains(err.Error(), "requires Linux rename without replacement") || published {
		t.Fatalf("unsupported publication: digest=%q published=%v err=%v", digest, published, err)
	}
	if _, statErr := root.Lstat(digest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("unsupported publication created digest directory: %v", statErr)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil || len(entries) != 0 {
		t.Fatalf("unsupported publication left files=%v err=%v", entries, err)
	}
}
