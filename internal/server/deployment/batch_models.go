package deployment

import (
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/resourcebatch"
	"aiseed.ai/aiseed/internal/server/store"
	"context"
	"errors"
)

const MaxBatchItems = resourcebatch.MaxItems

// BatchSelectionIDs validates the resource selection before any mutation.
func BatchSelectionIDs(ids []uint) ([]uint, error) { return resourcebatch.IDs(ids) }

func modelRemovalError(id uint, err error) error {
	switch {
	case id == 0:
		return invalid(productError(messages.ErrorModelIDInvalid, "invalid model id", nil))
	case errors.Is(err, store.ErrReferenced):
		return conflict(productError(messages.ErrorModelInUse, "The model is referenced by a deployment. Delete the related deployments first.", nil))
	case errors.Is(err, store.ErrCacheDeletionPending):
		return conflict(err)
	default:
		return err
	}
}

// CheckModelRegistrationDeletion returns the model and current refusal for a
// preview. Removal repeats these guards inside Store.DeleteModelForTenant's
// transaction.
func (s *Service) CheckModelRegistrationDeletion(ctx context.Context, id uint) (*store.Model, error) {
	tenantID := s.tenantID(ctx)
	if tenantID == 0 {
		return nil, store.ErrTenantContextRequired
	}
	model, err := s.d.Store.GetModelForTenant(id, tenantID)
	if err != nil {
		return nil, modelRemovalError(id, err)
	}
	return model, modelRemovalError(id, s.d.Store.CheckDeleteModelForTenant(id, tenantID))
}

// DeleteModelRegistration removes only control-plane registration and derived
// rows, reusing the existing store operation. No filesystem RPC is issued.
func (s *Service) DeleteModelRegistration(ctx context.Context, id uint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if id == 0 {
		return modelRemovalError(id, nil)
	}
	tenantID := s.tenantID(ctx)
	if tenantID == 0 {
		return store.ErrTenantContextRequired
	}
	return modelRemovalError(id, s.d.Store.DeleteModelForTenant(id, tenantID))
}

func (s *Service) BatchDeleteModelRegistrations(ctx context.Context, ids []uint) ([]resourcebatch.Outcome, error) {
	ids, err := resourcebatch.IDs(ids)
	if err != nil {
		return nil, invalid(err)
	}
	return resourcebatch.Run(ctx, ids, func(id uint) error { return s.DeleteModelRegistration(ctx, id) }), nil
}
