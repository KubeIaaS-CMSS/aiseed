package app

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/securefile"
	"aiseed.ai/aiseed/internal/server/bus"
	"aiseed.ai/aiseed/internal/server/selfinstall"
	"aiseed.ai/aiseed/internal/server/store"
)

func TestStartupRejectsSingleTenantDirectoryBeforeChangingFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "aiseed.db")
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE nodes (id INTEGER PRIMARY KEY, uuid TEXT)").Error; err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := pool.Close(); err != nil {
		t.Fatal(err)
	}
	credentialPath := filepath.Join(dir, "initial-credentials")
	if err := os.WriteFile(credentialPath, []byte("preserve-existing-credentials"), 0640); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	credentialInfo, err := os.Stat(credentialPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{DataDir: dir, AdminUser: "admin", AdminPassword: "aiseed-test-password-2026"}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	application, err := New(cfg, log)
	if application != nil {
		_ = application.Close()
	}
	if application != nil || !errors.Is(err, store.ErrSchemaIncompatible) {
		t.Fatalf("old installation admitted: app=%v err=%v", application != nil, err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("old database changed: %v", err)
	}
	afterCredentialInfo, err := os.Stat(credentialPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterCredentialInfo.Mode() != credentialInfo.Mode() || !afterCredentialInfo.ModTime().Equal(credentialInfo.ModTime()) {
		t.Fatal("rejected installation changed credential metadata")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("rejected installation created files: count=%d err=%v", len(entries), err)
	}
}

func TestStandaloneStartupDoesNotTrustThePrimaryGroup(t *testing.T) {
	for _, configPath := range []string{"", filepath.Join(t.TempDir(), "server.yaml")} {
		policy, err := startupCredentialPolicy(Config{ConfigPath: configPath})
		if err != nil || policy.Mode() != securefile.OwnerMode {
			t.Fatalf("standalone credential mode=%04o err=%v", policy.Mode(), err)
		}
	}
}

func TestStartupProtectsInitialCredentialsWithoutReadingTheirPassword(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "initial-credentials")
	if err := os.WriteFile(path, []byte("synthetic legacy credentials"), 0o664); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o664); err != nil {
		t.Fatal(err)
	}
	if err := protectStartupCredentials(Config{DataDir: dir, AdminPassword: "an explicit long passphrase"}, nil); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm()&0o007 != 0 {
		t.Fatalf("credentials remain public: info=%v err=%v", info, err)
	}
}

func TestStartupOnlyHardensBackupsBelongingToThisInstalledBinary(t *testing.T) {
	for _, installed := range []bool{false, true} {
		t.Run(map[bool]string{false: "standalone config", true: "installed binary"}[installed], func(t *testing.T) {
			dir := t.TempDir()
			cfg := Config{MetricsVictoriaMetricsURL: startTestVM(t), LogsVictoriaLogsURL: startTestVL(t), DataDir: filepath.Join(dir, "data"), ConfigPath: filepath.Join(dir, "aiseed.yaml")}
			layout := selfinstall.NewLayout(dir, cfg.DataDir, "")
			if err := os.MkdirAll(layout.BackupsDir, 0o755); err != nil {
				t.Fatal(err)
			}
			backup := layout.BackupPath("1.2.3", time.Date(2026, 11, 4, 1, 2, 3, 0, time.UTC))
			if err := os.WriteFile(backup, []byte("synthetic old archive"), 0o664); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(backup, 0o664); err != nil {
				t.Fatal(err)
			}
			if installed {
				executable, err := os.Executable()
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(executable, layout.Binary()); err != nil {
					t.Fatal(err)
				}
			}
			if err := protectStartupCredentials(cfg, nil); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(backup)
			if err != nil {
				t.Fatal(err)
			}
			want := os.FileMode(0o664)
			if installed {
				var policy securefile.Policy
				policy, err = selfinstall.SensitiveFilePolicy(layout)
				want = policy.Mode()
				if err != nil {
					t.Fatal(err)
				}
			}
			if info.Mode().Perm() != want {
				t.Fatalf("backup mode %04o, want %04o", info.Mode().Perm(), want)
			}
		})
	}
}

func TestNewRefusesWeakBootstrapBeforeCreatingUsersOrAPIKeys(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "aiseed.db")
	application, err := New(Config{MetricsVictoriaMetricsURL: startTestVM(t), LogsVictoriaLogsURL: startTestVL(t), DataDir: dir, DBPath: db, AdminUser: "admin", AdminPassword: "123"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err == nil || application != nil || !strings.Contains(err.Error(), "password") {
		t.Fatalf("weak bootstrap result: app=%v err=%v", application, err)
	}
	st, err := store.Open(db, bus.New())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var users int64
	if err := st.DB().Model(&store.User{}).Count(&users).Error; err != nil {
		t.Fatal(err)
	}
	if users != 0 || countLiveAPIKeys(t, st) != 0 {
		t.Fatalf("weak bootstrap left users=%d or an API key", users)
	}
}
