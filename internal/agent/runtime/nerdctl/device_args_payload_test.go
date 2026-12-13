package nerdctl

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDeviceDirectoryExpansionPreservesConsumedOptionPayload(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "uverbs0"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"--label", "--device=" + dir, "--device", dir}
	want := []string{"--label", "--device=" + dir, "--device", filepath.Join(dir, "uverbs0")}
	if got := expandDeviceDirs(args); !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %q, want %q", got, want)
	}
}
