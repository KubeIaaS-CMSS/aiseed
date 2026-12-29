package store

import (
	"encoding/json"
	"slices"

	"gorm.io/gorm"
)

// CreateInstances persists every rank of one replica generation in a single
// transaction, so a replica is written whole or not at all: a rank that fails
// to insert takes the ranks before it with it. reads[i], when given, are the
// model files insts[i] mounts. Each instance's created event is published only
// after the commit. Launch callers supply the files selected while planning;
// these snapshots must still match when the instance transaction commits.
func (s *Store) CreateInstances(insts []*Instance, reads [][]InstanceModelFile, planned ...ModelFile) error {
	return s.createInstances(insts, reads, planned, nil)
}

// CreateScheduledInstances rechecks the tenant's grants at commit. A plan
// made before a revoke or a GPU inventory change is no authority to start.
func (s *Store) CreateScheduledInstances(tenantID, deploymentID uint, insts []*Instance, reads [][]InstanceModelFile, planned ...ModelFile) error {
	if tenantID == 0 || deploymentID == 0 {
		return ErrTenantContextRequired
	}
	return s.createInstances(insts, reads, planned, func(tx *gorm.DB) error {
		return checkScheduledPlacement(tx, tenantID, deploymentID, insts)
	})
}

func (s *Store) createInstances(insts []*Instance, reads [][]InstanceModelFile, planned []ModelFile, check func(*gorm.DB) error) error {
	files, err := instanceReadFiles(s.db, reads)
	if err != nil {
		return err
	}
	refs := make([]FileRef, 0, len(files))
	for _, file := range files {
		refs = append(refs, FileRef{ModelID: file.ModelID, StorageID: file.StorageID, NodeID: file.NodeID})
	}
	release, ok := s.tryPinModelFiles(refs)
	if !ok {
		return ErrStateChanged
	}
	defer release()
	if len(planned) != 0 {
		files = make(map[uint]ModelFile, len(planned))
		for _, file := range planned {
			if previous, exists := files[file.ID]; exists && !sameModelFileIdentity(previous, file) {
				return ErrStateChanged
			}
			files[file.ID] = file
		}
	}
	var created []InstanceEvent
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		if check != nil {
			if err := check(tx); err != nil {
				return err
			}
		}
		if err := checkInstanceReadFiles(tx, reads, files); err != nil {
			return err
		}
		created = created[:0]
		for i, inst := range insts {
			ev, err := s.createInstance(tx, inst)
			if err != nil {
				return err
			}
			created = append(created, ev)
			if i >= len(reads) {
				continue
			}
			for _, read := range reads[i] {
				read.ID, read.InstanceID = 0, inst.ID
				if err := tx.Create(&read).Error; err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	for _, ev := range created {
		s.observe(ev, nil)
	}
	for _, inst := range insts {
		s.Bus.PublishChange("instance", inst.UUID, "created")
	}
	return nil
}

func checkScheduledPlacement(tx *gorm.DB, tenantID, deploymentID uint, insts []*Instance) error {
	scoped := &Store{db: tx}
	dep, err := scoped.GetDeploymentForTenant(deploymentID, tenantID)
	if err != nil {
		return err
	}
	if dep.State != DeployActive {
		return ErrStateChanged
	}
	if dep.ExpansionBlocked {
		return ErrDeploymentExpansionBlocked
	}
	tenant, err := scoped.TenantByID(tenantID)
	if err != nil {
		return err
	}
	if tenant.Status != TenantStatusActive {
		return ErrTenantSuspended
	}
	ids := make([]uint, 0, len(insts))
	for _, in := range insts {
		if in == nil || in.DeploymentID != deploymentID || in.NodeID == 0 {
			return ErrStateChanged
		}
		ids = append(ids, in.NodeID)
	}
	if len(ids) == 0 {
		return ErrStateChanged
	}
	allowed, err := scoped.resourceIDsForTenantAction(tenantID, ResourceTypeNode, GrantActionUse, ids...)
	if err != nil {
		return err
	}
	byID := make(map[uint]*Node, len(allowed))
	nodes := make([]Node, len(allowed))
	for i, id := range allowed {
		nodes[i].ID = id
		byID[id] = &nodes[i]
	}
	// filterTenantCards expects the inventory to be attached to each node.
	var cards []GPU
	if len(allowed) != 0 {
		if err := tx.Where("node_id IN ?", allowed).Find(&cards).Error; err != nil {
			return err
		}
		for _, card := range cards {
			n := byID[card.NodeID]
			n.GPUs = append(n.GPUs, card)
		}
		if err := scoped.filterTenantCards(nodes, cards, tenantID, GrantActionUse); err != nil {
			return err
		}
	}
	for _, in := range insts {
		node := byID[in.NodeID]
		if node == nil {
			return ErrDeploymentGrantPlacement
		}
		var indexes []int
		var idents []string
		if json.Unmarshal([]byte(in.GPUIndexes), &indexes) != nil ||
			(in.GPUIdents != "" && json.Unmarshal([]byte(in.GPUIdents), &idents) != nil) {
			return ErrStateChanged
		}
		if !slices.Equal(CardIdentsFor(node, indexes), idents) {
			return ErrDeploymentGrantPlacement
		}
		for _, idx := range indexes {
			if _, ok := node.GPUByIndex(idx); !ok {
				return ErrDeploymentGrantPlacement
			}
		}
	}
	return nil
}
