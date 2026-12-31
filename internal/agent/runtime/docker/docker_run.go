package docker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/agent/runtime"
)

// Run starts a detached container while retaining its exact creation identity
// for failed-start and abandoned-run cleanup.
func (d *Driver) Run(ctx context.Context, spec runtime.WorkloadSpec) (string, error) {
	d.runMu.Lock()
	if d.pendingRuns[spec.Name] != nil {
		d.runMu.Unlock()
		return "", fmt.Errorf("Docker container %s has a pending run or cleanup", spec.Name)
	}
	if d.pendingRuns == nil {
		d.pendingRuns = make(map[string]*pendingRun)
	}
	attempt := rand.Text()
	d.pendingRuns[spec.Name] = &pendingRun{attempt: attempt}
	d.runMu.Unlock()
	cidDir, err := os.MkdirTemp("", "aiseed-docker-run-")
	if err != nil {
		d.finishRun(spec.Name, attempt, "", nil)
		return "", fmt.Errorf("prepare Docker container ID file: %w", err)
	}
	cidPath := filepath.Join(cidDir, "cid")
	labels := make(map[string]string, len(spec.Labels)+1)
	maps.Copy(labels, spec.Labels)
	labels[runAttemptLabel] = attempt
	spec.Labels = labels
	args := buildRunArgs(spec)
	args = append(args[:2], append([]string{"--cidfile", cidPath}, args[2:]...)...)
	return runtime.RunDetached(ctx, runtime.DetachedRun{
		CLI: "docker", Args: args, Name: spec.Name, Remove: d.remove,
		Timeout: runTimeout, AbandonGrace: abandonGrace,
		OnComplete: func(id string, err error) { d.finishRun(spec.Name, attempt, id, err) },
		CreatedID: func() (string, error) {
			// RunDetached invokes this only after the CLI has exited, including
			// background timeout cleanup, so Docker can still write a late ID.
			defer os.RemoveAll(cidDir)
			cid, err := os.ReadFile(cidPath)
			if errors.Is(err, os.ErrNotExist) {
				return "", nil
			}
			if err != nil {
				return "", fmt.Errorf("read Docker container ID: %w", err)
			}
			id := strings.TrimSpace(string(cid))
			if id == "" {
				return "", errEmptyContainerID
			}
			return id, nil
		},
	})
}

// Overridden by tests; zero selects the runtime package defaults.
var runTimeout, abandonGrace time.Duration

const runAttemptLabel = "aiseed.run-attempt"

var errEmptyContainerID = errors.New("Docker recorded an empty container ID")

type pendingRun struct {
	attempt    string
	id         string
	cleanupErr error
}

func (d *Driver) finishRun(name, attempt, id string, cleanupErr error) {
	d.runMu.Lock()
	defer d.runMu.Unlock()
	pending := d.pendingRuns[name]
	if pending == nil || pending.attempt != attempt {
		return
	}
	if cleanupErr == nil {
		delete(d.pendingRuns, name)
	} else {
		d.pendingRuns[name] = &pendingRun{attempt: attempt, id: id, cleanupErr: cleanupErr}
	}
}

func (d *Driver) checkPendingRun(ctx context.Context, name string) (bool, error) {
	d.runMu.Lock()
	pending := d.pendingRuns[name]
	d.runMu.Unlock()
	if pending == nil {
		return false, nil
	}
	if pending.cleanupErr == nil {
		return true, fmt.Errorf("Docker container %s has a pending run; creation has not finished", name)
	}
	id := pending.id
	if id == "" {
		info, err := d.InspectWorkload(ctx, name)
		if errors.Is(err, runtime.ErrContainerNotFound) {
			if errors.Is(pending.cleanupErr, errEmptyContainerID) && !errors.Is(pending.cleanupErr, runtime.ErrRunClientKilled) {
				return true, nil
			}
			return true, fmt.Errorf("Docker container %s creation remains unconfirmed: %w", name, pending.cleanupErr)
		}
		if err != nil {
			return true, fmt.Errorf("Docker container %s creation remains unconfirmed: %w", name, errors.Join(pending.cleanupErr, err))
		}
		if info.Labels[runAttemptLabel] != pending.attempt {
			return true, fmt.Errorf("Docker container %s creation remains unconfirmed: run attempt label does not match", name)
		}
		id = info.ContainerID
	}
	if err := d.remove(ctx, id); err != nil {
		return true, fmt.Errorf("Docker container %s cleanup pending: %w", name, err)
	}
	d.runMu.Lock()
	if d.pendingRuns[name] == pending {
		delete(d.pendingRuns, name)
	}
	d.runMu.Unlock()
	return true, nil
}
