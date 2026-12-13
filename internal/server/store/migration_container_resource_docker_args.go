package store

import (
	"encoding/json"
	"fmt"
	"strconv"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/server/dockerlimits"
)

// moveContainerLimitsOutOfDockerArgs converts legacy limits atomically. A
// configuration without an equivalent typed representation refuses migration
// rather than deleting input or choosing between conflicting values (ADR 0095).
func moveContainerLimitsOutOfDockerArgs(db *gorm.DB) error {
	if err := moveDeploymentLimitsOutOfDockerArgs(db); err != nil {
		return err
	}
	return moveSpecLimitsOutOfDockerArgs(db)
}

func moveDeploymentLimitsOutOfDockerArgs(db *gorm.DB) error {
	if !db.Migrator().HasTable(&Deployment{}) {
		return nil
	}
	var rows []struct {
		ID                 uint
		Name               string
		ContainerOverrides string
		TemplateSnapshot   string
		CPULimitMillis     int64
		MemoryLimitBytes   int64
	}
	if err := db.Model(&Deployment{}).
		Select("id, name, container_overrides, template_snapshot, cpu_limit_millis, memory_limit_bytes").
		Where("container_overrides LIKE ? OR template_snapshot LIKE ?", `%"docker_args"%`, `%"docker_args"%`).
		Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		updates := map[string]any{}
		overrides, moved, changed, err := moveLimitsInDocument(row.ContainerOverrides, "deployment", row.Name)
		if err != nil {
			return err
		}
		if err := checkMovedLimits(row.CPULimitMillis, row.MemoryLimitBytes, moved); err != nil {
			return fmt.Errorf("deployment %q: %w", row.Name, err)
		}
		if changed {
			updates["container_overrides"] = overrides
			if moved.cpuMillis != 0 && row.CPULimitMillis == 0 {
				updates["cpu_limit_millis"] = moved.cpuMillis
			}
			if moved.memoryBytes != 0 && row.MemoryLimitBytes == 0 {
				updates["memory_limit_bytes"] = moved.memoryBytes
			}
		}
		snapshot, movedTemplate, changed, err := moveLimitsInDocument(row.TemplateSnapshot, "deployment template snapshot", row.Name)
		if err != nil {
			return err
		}
		if changed {
			snapshot, err := setSnapshotLimits(snapshot, movedTemplate)
			if err != nil {
				return fmt.Errorf("deployment %q template snapshot: %w", row.Name, err)
			}
			updates["template_snapshot"] = snapshot
		}
		if len(updates) == 0 {
			continue
		}
		if err := db.Model(&Deployment{}).Where("id = ?", row.ID).UpdateColumns(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

func moveSpecLimitsOutOfDockerArgs(db *gorm.DB) error {
	if !db.Migrator().HasTable(&InferenceSpecRow{}) {
		return nil
	}
	var rows []struct {
		ID               uint
		Name             string
		DockerArgs       string
		CPULimitMillis   int64
		MemoryLimitBytes int64
	}
	if err := db.Model(&InferenceSpecRow{}).Select("id, name, docker_args, cpu_limit_millis, memory_limit_bytes").
		Where("docker_args LIKE ?", `%-%`).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var args []string
		if err := json.Unmarshal([]byte(row.DockerArgs), &args); err != nil {
			return fmt.Errorf("template spec %q docker args: %w", row.Name, err)
		}
		kept, moved, err := moveLimitArgs(args, "template spec", row.Name)
		if err != nil {
			return err
		}
		if err := checkMovedLimits(row.CPULimitMillis, row.MemoryLimitBytes, moved); err != nil {
			return fmt.Errorf("template spec %q: %w", row.Name, err)
		}
		if moved == (movedLimits{}) {
			continue
		}
		encoded, err := json.Marshal(kept)
		if err != nil {
			return err
		}
		updates := map[string]any{"docker_args": string(encoded)}
		if moved.cpuMillis != 0 && row.CPULimitMillis == 0 {
			updates["cpu_limit_millis"] = moved.cpuMillis
		}
		if moved.memoryBytes != 0 && row.MemoryLimitBytes == 0 {
			updates["memory_limit_bytes"] = moved.memoryBytes
		}
		if err := db.Model(&InferenceSpecRow{}).Where("id = ?", row.ID).UpdateColumns(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

// movedLimits are the limits taken out of one layer's docker args; zero is
// none.
type movedLimits struct {
	cpuMillis, memoryBytes int64
}

func moveLimitArgs(args []string, kind, name string) ([]string, movedLimits, error) {
	kept, limits, err := dockerlimits.Split(args)
	if err != nil {
		return nil, movedLimits{}, fmt.Errorf("%s %q: %w", kind, name, err)
	}
	return kept, movedLimits{cpuMillis: limits.CPUMillis, memoryBytes: limits.MemoryBytes}, nil
}

func checkMovedLimits(cpu, memory int64, moved movedLimits) error {
	if cpu != 0 && moved.cpuMillis != 0 && cpu != moved.cpuMillis {
		return fmt.Errorf("CPU field %d conflicts with docker args %d", cpu, moved.cpuMillis)
	}
	if memory != 0 && moved.memoryBytes != 0 && memory != moved.memoryBytes {
		return fmt.Errorf("memory field %d conflicts with docker args %d", memory, moved.memoryBytes)
	}
	return nil
}

// moveLimitsInDocument takes the limit options out of the docker_args of a
// JSON object (a deployment's container overrides, a template snapshot). Every
// other key keeps its bytes; changed is false when there was nothing to move.
func moveLimitsInDocument(document, kind, name string) (string, movedLimits, bool, error) {
	doc := map[string]json.RawMessage{}
	if document == "" {
		return document, movedLimits{}, false, nil
	}
	if err := json.Unmarshal([]byte(document), &doc); err != nil {
		return document, movedLimits{}, false, fmt.Errorf("%s %q: %w", kind, name, err)
	}
	if doc == nil {
		return document, movedLimits{}, false, nil
	}
	var args []string
	raw, ok := doc["docker_args"]
	if !ok {
		return document, movedLimits{}, false, nil
	}
	if err := json.Unmarshal(raw, &args); err != nil {
		return document, movedLimits{}, false, fmt.Errorf("%s %q docker args: %w", kind, name, err)
	}
	kept, moved, err := moveLimitArgs(args, kind, name)
	if err != nil {
		return document, movedLimits{}, false, err
	}
	if moved == (movedLimits{}) {
		return document, movedLimits{}, false, nil
	}
	if len(kept) == 0 {
		delete(doc, "docker_args")
	} else {
		encoded, err := json.Marshal(kept)
		if err != nil {
			return document, movedLimits{}, false, err
		}
		doc["docker_args"] = encoded
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return document, movedLimits{}, false, err
	}
	return string(encoded), moved, true, nil
}

// setSnapshotLimits writes the moved limits into a snapshot's
// cpu_limit_millis and memory_limit_bytes keys, unless they already state one.
func setSnapshotLimits(document string, moved movedLimits) (string, error) {
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal([]byte(document), &doc); err != nil {
		return "", err
	}
	for key, value := range map[string]int64{"cpu_limit_millis": moved.cpuMillis, "memory_limit_bytes": moved.memoryBytes} {
		var stated int64
		if raw, ok := doc[key]; ok && json.Unmarshal(raw, &stated) == nil && stated != 0 {
			if value != 0 && stated != value {
				return "", fmt.Errorf("snapshot %s conflicts with docker args", key)
			}
			continue
		}
		if value != 0 {
			doc[key] = json.RawMessage(strconv.FormatInt(value, 10))
		}
	}
	encoded, err := json.Marshal(doc)
	return string(encoded), err
}
