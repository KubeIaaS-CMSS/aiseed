package storeplane

import (
	"errors"

	"aiseed.ai/aiseed/internal/server/proxy/plane"
	"aiseed.ai/aiseed/internal/server/store"
)

func (s *Source) TenantActive(id uint) (bool, error) {
	tenant, err := s.TenantByID(id)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return tenant.Status == store.TenantStatusActive, nil
}

func (s *Source) ReserveRequestSlot(tenantID, requestID uint) (bool, error) {
	policy, _, err := s.TenantQuota(tenantID, store.QuotaConcurrentRequest)
	if err != nil || policy.Limit <= 0 {
		return false, err
	}
	err = s.ReserveTenantResourcesPending(tenantID, store.TenantRequestQuotaResourceType, requestID, map[string]int64{store.QuotaConcurrentRequest: 1})
	var exceeded *store.QuotaExceededError
	if errors.As(err, &exceeded) {
		return false, plane.ErrRequestQuotaExceeded
	}
	return err == nil, err
}

func (s *Source) RenewRequestSlot(tenantID, requestID uint) error {
	return s.RenewTenantReservations(tenantID, store.TenantRequestQuotaResourceType, requestID)
}

func (s *Source) ReleaseRequestSlot(tenantID, requestID uint) error {
	return s.ReleaseTenantReservations(tenantID, store.TenantRequestQuotaResourceType, requestID)
}
