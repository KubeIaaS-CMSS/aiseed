package store

import (
	"errors"
	"testing"

	"gorm.io/gorm"

	"aiseed.ai/aiseed/internal/proto"
)

func TestCreateInstancesRejectsUnavailableModelFiles(t *testing.T) {
	for _, state := range []string{"missing", proto.MFDeleting, proto.MFPending} {
		t.Run(state, func(t *testing.T) {
			f := newStorageFixture(t)
			fileID := uint(99999)
			if state != "missing" {
				file, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.nfs.ID, Path: "org/model", State: state})
				if err != nil {
					t.Fatal(err)
				}
				fileID = file.ID
			}
			dep, err := f.st.CreateDeployment(&Deployment{TenantID: testTenantID(t, f.st), Name: "reader", ServedName: "reader", ModelID: f.model.ID, State: DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			sub := f.st.Bus.Subscribe(8, "instance")
			defer sub.Close()
			err = f.st.CreateInstances([]*Instance{{UUID: "reader-0", DeploymentID: dep.ID, NodeID: f.n1.ID}}, [][]InstanceModelFile{{{ModelID: f.model.ID, ModelFileID: fileID, HostPath: "/mnt/nfs/org/model"}}})
			if !errors.Is(err, ErrStateChanged) {
				t.Errorf("unavailable file accepted: %v", err)
			}
			if _, err := f.st.InstanceByUUID("reader-0"); !errors.Is(err, ErrNotFound) {
				t.Errorf("refused reader persisted: %v", err)
			}
			var count int64
			if err := f.st.DB().Model(&InstanceModelFile{}).Count(&count).Error; err != nil || count != 0 {
				t.Errorf("refused read records=%d error=%v", count, err)
			}
			select {
			case ev := <-sub.C():
				t.Errorf("refused generation published: %+v", ev)
			default:
			}
		})
	}
}

func TestCreateInstancesRechecksPlannedFileIdentity(t *testing.T) {
	for _, field := range []string{"path", "storage", "node", "acquisition", "transfer", "state"} {
		t.Run(field, func(t *testing.T) {
			f := newStorageFixture(t)
			file, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.nfs.ID, Path: "org/model", State: proto.MFPresent, Acquisition: proto.ModelAcquireImported})
			if err != nil {
				t.Fatal(err)
			}
			planned := *file
			switch field {
			case "path":
				planned.Path += "-old"
			case "storage":
				planned.StorageID++
			case "node":
				planned.NodeID++
			case "acquisition":
				planned.Acquisition = proto.ModelAcquireRegistered
			case "transfer":
				planned.TransferID = "old-transfer"
			case "state":
				planned.State = proto.MFRegistered
			}
			dep, err := f.st.CreateDeployment(&Deployment{TenantID: testTenantID(t, f.st), Name: "planned", ServedName: "planned", ModelID: f.model.ID, State: DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			err = f.st.CreateInstances([]*Instance{{UUID: "planned-0", DeploymentID: dep.ID, NodeID: f.n1.ID}}, [][]InstanceModelFile{{{ModelID: f.model.ID, ModelFileID: file.ID, HostPath: "/mnt/nfs/org/model"}}}, planned)
			if !errors.Is(err, ErrStateChanged) {
				t.Fatalf("stale %s accepted: %v", field, err)
			}
			if _, err := f.st.InstanceByUUID("planned-0"); !errors.Is(err, ErrNotFound) {
				t.Fatalf("stale generation persisted: %v", err)
			}
			if len(f.st.cacheLifecycle.files) != 0 {
				t.Fatalf("refused generation leaked reservations: %+v", f.st.cacheLifecycle.files)
			}
		})
	}
}

func TestCreateInstancesHoldsFileReservationThroughTransaction(t *testing.T) {
	for _, fail := range []bool{false, true} {
		name := "commit"
		if fail {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			f := newStorageFixture(t)
			file, err := f.st.UpsertModelFile(&ModelFile{ModelID: f.model.ID, StorageID: f.nfs.ID, Path: "org/model", State: proto.MFPresent})
			if err != nil {
				t.Fatal(err)
			}
			dep, err := f.st.CreateDeployment(&Deployment{TenantID: testTenantID(t, f.st), Name: "transaction", ServedName: "transaction", ModelID: f.model.ID, State: DeployActive})
			if err != nil {
				t.Fatal(err)
			}
			visited := false
			failure := errors.New("injected model reference insert failure")
			if err := f.st.DB().Callback().Create().Before("gorm:create").Register("assert-file-reservation", func(tx *gorm.DB) {
				if tx.Statement.Table != "instance_model_files" {
					return
				}
				visited = true
				if release, ok := f.st.TryEvictModelFile(FileRef{ModelID: file.ModelID, StorageID: file.StorageID}); ok {
					release()
					t.Error("shared deletion crossed reader transaction")
				}
				if fail {
					tx.AddError(failure)
				}
			}); err != nil {
				t.Fatal(err)
			}
			err = f.st.CreateInstances([]*Instance{{UUID: "transaction-0", DeploymentID: dep.ID, NodeID: f.n1.ID}}, [][]InstanceModelFile{{{ModelID: f.model.ID, ModelFileID: file.ID, HostPath: "/mnt/nfs/org/model"}}}, *file)
			if !visited || (fail && !errors.Is(err, failure)) || (!fail && err != nil) {
				t.Fatalf("transaction visited=%t failure=%t error=%v", visited, fail, err)
			}
			if len(f.st.cacheLifecycle.files) != 0 {
				t.Fatalf("transaction leaked reservations: %+v", f.st.cacheLifecycle.files)
			}
			inst, err := f.st.InstanceByUUID("transaction-0")
			if fail {
				if !errors.Is(err, ErrNotFound) {
					t.Fatalf("rolled back instance remains: %v", err)
				}
			} else if err != nil || inst.ID == 0 {
				t.Fatalf("committed instance absent: %v", err)
			}
		})
	}
}
