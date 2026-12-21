package controller

import (
	"context"
	"errors"
	"sync"
	"testing"

	"aiseed.ai/aiseed/internal/server/provider"
	"aiseed.ai/aiseed/internal/server/store"
)

type modelFileLaunchMutation struct {
	*recordingInferenceNodeHandler
	once   sync.Once
	mutate func()
}

func (m *modelFileLaunchMutation) BeforeCreate(context.Context, provider.InferenceNodeCreateRequest) error {
	m.once.Do(m.mutate)
	return nil
}

func TestLaunchRejectsModelFileChangedAfterPlanning(t *testing.T) {
	for _, pd := range []bool{false, true} {
		name := "ordinary"
		if pd {
			name = "pd"
		}
		t.Run(name, func(t *testing.T) {
			c, dep, _ := cacheGuardFixture(t, pd)
			mutated := false
			c.SetInferenceNodeLifecycleHandler(&modelFileLaunchMutation{
				recordingInferenceNodeHandler: &recordingInferenceNodeHandler{},
				mutate: func() {
					files, err := c.store.ModelFilesForModel(dep.ModelID)
					if err != nil || len(files) == 0 {
						t.Fatalf("ready model files: %v %v", files, err)
					}
					for _, file := range files {
						if _, err := c.store.UpsertModelFile(&store.ModelFile{ModelID: file.ModelID, StorageID: file.StorageID, NodeID: file.NodeID, Path: file.Path + "-replaced"}); err != nil {
							t.Fatal(err)
						}
					}
					mutated = true
				},
			})
			err := c.reconcileDeployment(t.Context(), dep.ID)
			if !mutated || !errors.Is(err, store.ErrStateChanged) {
				t.Errorf("launch accepted stale path: mutated=%t err=%v", mutated, err)
			}
			instances, err := c.store.InstancesForDeployment(dep.ID)
			if err != nil || len(instances) != 0 {
				t.Fatalf("stale generation persisted: count=%d error=%v", len(instances), err)
			}
		})
	}
}
