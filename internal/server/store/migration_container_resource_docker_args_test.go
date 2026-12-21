package store

import (
	"errors"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func openLimitsMigrationDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&SchemaMigration{}, &Deployment{}, &InferenceSpecRow{}); err != nil {
		t.Fatal(err)
	}
	return db
}

// limitsMigrationFixture is what an installation upgrading to typed container
// limits holds: limits written into docker args in every spelling docker
// takes, in a deployment's own overrides, its template snapshot and a template
// spec, beside rows that state none.
func limitsMigrationFixture(t *testing.T, db *gorm.DB) {
	t.Helper()
	deployments := []Deployment{
		{Name: "cpus-and-memory", ContainerOverrides: `{"docker_args":["--cpus=2.5","--ulimit","memlock=-1","--memory","64g"],"env":{"A":"1"}}`},
		{Name: "quota-and-short", ContainerOverrides: `{"docker_args":["--cpu-quota=150000","--cpu-period","50000","-m1.5g"]}`},
		{Name: "inline-bundle", ContainerOverrides: `{"docker_args":["-itm8g"]}`},
		{Name: "stated-already", ContainerOverrides: `{"docker_args":["-itm","8g"]}`, MemoryLimitBytes: 8 << 30},
		{Name: "nothing-to-move", ContainerOverrides: `{"env":{"B":"2"},"docker_args":["--ipc=host","--cpuset-cpus","0-7"]}`},
		{Name: "template-memory", CatalogSelectionSnapshot: `{"docker_args":["--memory=32g","--cap-add=SYS_PTRACE"],"engine":"vllm","gpus":{"vendor":"nvidia","count":1},"shm_bytes":1024}`},
		{Name: "old-snapshot", CatalogSelectionSnapshot: `{"docker_args":["--cap-add=SYS_PTRACE"],"engine":"vllm","shm_bytes":1024}`},
	}
	for i := range deployments {
		if err := db.Create(&deployments[i]).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, spec := range []InferenceSpecRow{
		{Name: "spec-memory", DockerArgs: `["--memory","96g","--cap-add=SYS_PTRACE"]`},
		{Name: "spec-cpus", DockerArgs: `["--cpus=8"]`},
		{Name: "spec-plain", DockerArgs: `["--cap-add=SYS_NICE"]`},
	} {
		if err := db.Create(&spec).Error; err != nil {
			t.Fatal(err)
		}
	}
}

type limitsRow struct {
	ContainerOverrides, TemplateSnapshot string
	CPULimitMillis, MemoryLimitBytes     int64
}

func readLimitsRow(t *testing.T, db *gorm.DB, name string) limitsRow {
	t.Helper()
	var row limitsRow
	if err := db.Model(&Deployment{}).Select("container_overrides, template_snapshot, cpu_limit_millis, memory_limit_bytes").Where("name = ?", name).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func readSpecLimits(t *testing.T, db *gorm.DB, name string) (string, int64, int64) {
	t.Helper()
	var row struct {
		DockerArgs                       string
		CPULimitMillis, MemoryLimitBytes int64
	}
	if err := db.Model(&InferenceSpecRow{}).Select("docker_args, cpu_limit_millis, memory_limit_bytes").Where("name = ?", name).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.DockerArgs, row.CPULimitMillis, row.MemoryLimitBytes
}

// The upgrade moves every limit written in docker args into the typed fields
// (ADR 0095and the 2026-12-04 amendment): no limit option is left
// in a deployment's overrides, a template snapshot or a template spec, unrepresentable inputs are refused, and rows without such an option keep
// their bytes.
func TestContainerLimitsMoveOutOfDockerArgs(t *testing.T) {
	db := openLimitsMigrationDB(t)
	limitsMigrationFixture(t, db)
	m := migrationByVersion(t, 259)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]limitsRow{
		"cpus-and-memory": {ContainerOverrides: `{"docker_args":["--ulimit","memlock=-1"],"env":{"A":"1"}}`, CPULimitMillis: 2500, MemoryLimitBytes: 64 << 30},
		// 150000/50000 is three CPUs; 1.5g is docker's 1610612736 bytes.
		"quota-and-short": {ContainerOverrides: `{}`, CPULimitMillis: 3000, MemoryLimitBytes: 1610612736},
		"inline-bundle":   {ContainerOverrides: `{"docker_args":["-it"]}`, MemoryLimitBytes: 8 << 30},
		// The field already states a limit: it stays, the option still goes;
		// -itm keeps its -it.
		"stated-already":  {ContainerOverrides: `{"docker_args":["-it"]}`, MemoryLimitBytes: 8 << 30},
		"nothing-to-move": {ContainerOverrides: `{"env":{"B":"2"},"docker_args":["--ipc=host","--cpuset-cpus","0-7"]}`},
		"template-memory": {TemplateSnapshot: `{"docker_args":["--cap-add=SYS_PTRACE"],"engine":"vllm","gpus":{"vendor":"nvidia","count":1},"memory_limit_bytes":34359738368,"shm_bytes":1024}`},
		// A snapshot written before the keys existed and with no limit to
		// move is left as it is: it reads 0, inherit.
		"old-snapshot": {TemplateSnapshot: `{"docker_args":["--cap-add=SYS_PTRACE"],"engine":"vllm","shm_bytes":1024}`},
	} {
		if got := readLimitsRow(t, db, name); got != want {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, want)
		}
	}
	for name, want := range map[string]struct {
		args        string
		cpu, memory int64
	}{
		"spec-memory": {`["--cap-add=SYS_PTRACE"]`, 0, 96 << 30},
		"spec-cpus":   {`[]`, 8000, 0},
		"spec-plain":  {`["--cap-add=SYS_NICE"]`, 0, 0},
	} {
		if args, cpu, memory := readSpecLimits(t, db, name); args != want.args || cpu != want.cpu || memory != want.memory {
			t.Errorf("%s: args %s cpu %d memory %d, want %+v", name, args, cpu, memory, want)
		}
	}
	var marker SchemaMigration
	if err := db.First(&marker, 259).Error; err != nil || marker.Name != "container_limits_out_of_docker_args" {
		t.Fatalf("marker = %+v err=%v", marker, err)
	}
	// Run again, with and without the marker: there is nothing left to move.
	before := readLimitsRow(t, db, "cpus-and-memory")
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DELETE FROM schema_migrations WHERE version = 259").Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	if got := readLimitsRow(t, db, "cpus-and-memory"); got != before {
		t.Fatalf("a second run changed the row: %+v", got)
	}
}

// A failure part way leaves every row and the marker as they were.
func TestContainerLimitsMigrationRollsBack(t *testing.T) {
	db := openLimitsMigrationDB(t)
	limitsMigrationFixture(t, db)
	m := migrationByVersion(t, 259)
	injected := errors.New("injected container limits failure")
	failing := migration{Version: m.Version, Name: m.Name, Apply: func(tx *gorm.DB) error {
		if err := m.Apply(tx); err != nil {
			return err
		}
		return injected
	}}
	if err := migrateDB(db, []migration{failing}); !errors.Is(err, injected) {
		t.Fatalf("err = %v", err)
	}
	if got := readLimitsRow(t, db, "cpus-and-memory"); got.CPULimitMillis != 0 || !strings.Contains(got.ContainerOverrides, "--cpus=2.5") {
		t.Fatalf("rolled back row = %+v", got)
	}
	if args, _, memory := readSpecLimits(t, db, "spec-memory"); memory != 0 || !strings.Contains(args, "96g") {
		t.Fatalf("rolled back spec = %s %d", args, memory)
	}
	if countMarkers(t, db, m.Name) != 0 {
		t.Fatal("the marker outlived the rollback")
	}
}

// A failed conversion leaves all previously visited rows and its marker
// unchanged; fixing the input allows the same migration to run afterwards.
func TestContainerLimitsMigrationRejectsLossyInputAtomically(t *testing.T) {
	for _, bad := range []struct {
		name, own, snapshot, spec string
		typed                     int64
	}{
		{name: "invalid", own: `{"docker_args":["--memory=lots"]}`},
		{name: "cpu conflict", own: `{"docker_args":["--cpus=4","--cpu-quota=200000"]}`},
		{name: "direct cgroup", own: `{"docker_args":["--cgroup-conf=memory.max=max"]}`},
		{name: "image terminator", own: `{"docker_args":["--","alpine:3"]}`},
		{name: "reservation", own: `{"docker_args":["--memory-reservation=8g"]}`},
		{name: "swap", own: `{"docker_args":["--memory=8g","--memory-swap=-1"]}`},
		{name: "typed conflict", own: `{"docker_args":["--memory=16g"]}`, typed: 8 << 30},
		{name: "snapshot conflict", snapshot: `{"docker_args":["--memory=16g"],"memory_limit_bytes":8589934592}`},
		{name: "bad template", spec: `["--memory-reservation=8g"]`},
	} {
		t.Run(bad.name, func(t *testing.T) {
			db := openLimitsMigrationDB(t)
			good := Deployment{Name: "first", ContainerOverrides: `{"docker_args":["--memory=4g"]}`}
			if err := db.Create(&good).Error; err != nil {
				t.Fatal(err)
			}
			broken := Deployment{Name: "broken", ContainerOverrides: bad.own, CatalogSelectionSnapshot: bad.snapshot, MemoryLimitBytes: bad.typed}
			if err := db.Create(&broken).Error; err != nil {
				t.Fatal(err)
			}
			spec := InferenceSpecRow{Name: "broken-spec", DockerArgs: bad.spec}
			if bad.spec != "" {
				if err := db.Create(&spec).Error; err != nil {
					t.Fatal(err)
				}
			}
			before := readLimitsRow(t, db, "broken")
			m := migrationByVersion(t, 259)
			if err := migrateDB(db, []migration{m}); err == nil {
				t.Fatal("lossy conversion passed")
			}
			if got := readLimitsRow(t, db, "first"); got.MemoryLimitBytes != 0 || got.ContainerOverrides != good.ContainerOverrides {
				t.Fatalf("earlier row changed: %+v", got)
			}
			if got := readLimitsRow(t, db, "broken"); got != before {
				t.Fatalf("bad row changed: %+v", got)
			}
			if countMarkers(t, db, m.Name) != 0 {
				t.Fatal("failed migration left marker")
			}
			if err := db.Model(&Deployment{}).Where("id = ?", broken.ID).Updates(map[string]any{"container_overrides": "", "template_snapshot": ""}).Error; err != nil {
				t.Fatal(err)
			}
			if bad.spec != "" {
				if err := db.Model(&InferenceSpecRow{}).Where("id = ?", spec.ID).Update("docker_args", `[]`).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := migrateDB(db, []migration{m}); err != nil {
				t.Fatalf("restart after fixing input: %v", err)
			}
		})
	}
}

func TestContainerLimitsMigrationKeepsExplicitUnlimited(t *testing.T) {
	db := openLimitsMigrationDB(t)
	for _, arg := range []string{"--cpus=0", "--cpu-quota=-1", "--memory=0"} {
		dep := Deployment{Name: arg, ContainerOverrides: `{"docker_args":["` + arg + `"]}`, CatalogSelectionSnapshot: `{"docker_args":["--memory=8g","--cpus=2"]}`}
		if err := db.Create(&dep).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&Deployment{Name: "snapshot-unlimited", CatalogSelectionSnapshot: `{"docker_args":["--memory=0","--cpus=0"]}`}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&InferenceSpecRow{Name: "unlimited", DockerArgs: `["--memory=0","--cpus=0"]`}).Error; err != nil {
		t.Fatal(err)
	}
	m := migrationByVersion(t, 259)
	if err := migrateDB(db, []migration{m}); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"--cpus=0", "--cpu-quota=-1", "--memory=0"} {
		row := readLimitsRow(t, db, arg)
		if arg == "--memory=0" && row.MemoryLimitBytes != -1 {
			t.Fatalf("memory inherited instead of unlimited: %+v", row)
		}
		if arg != "--memory=0" && row.CPULimitMillis != -1 {
			t.Fatalf("CPU inherited instead of unlimited: %+v", row)
		}
		if !strings.Contains(row.TemplateSnapshot, `"memory_limit_bytes":8589934592`) {
			t.Fatalf("template lost its own limits: %+v", row)
		}
	}
	snapshot := readLimitsRow(t, db, "snapshot-unlimited").TemplateSnapshot
	if !strings.Contains(snapshot, `"memory_limit_bytes":-1`) || !strings.Contains(snapshot, `"cpu_limit_millis":-1`) {
		t.Fatalf("snapshot lost unlimited: %s", snapshot)
	}
	_, cpu, memory := readSpecLimits(t, db, "unlimited")
	if cpu != -1 || memory != -1 {
		t.Fatalf("template unlimited: cpu=%d memory=%d", cpu, memory)
	}
}
