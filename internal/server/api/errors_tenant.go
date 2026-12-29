package api

import "aiseed.ai/aiseed/internal/server/messages"

const (
	ErrorTenantContextRequired    = "TENANT_CONTEXT_REQUIRED"
	ErrorTenantMembershipRequired = "TENANT_MEMBERSHIP_REQUIRED"
	ErrorTenantMembershipInactive = "TENANT_MEMBERSHIP_INACTIVE"
	ErrorTenantSuspended          = messages.ErrorTenantSuspended
	ErrorTenantSwitchRequired     = "TENANT_SWITCH_REQUIRED"
	ErrorTenantMemberExists       = "TENANT_MEMBER_EXISTS"
	ErrorTenantInvitationNotFound = "TENANT_INVITATION_NOT_FOUND"
	ErrorTenantLastAdmin          = "TENANT_LAST_ADMIN"
	ErrorTenantRecoveryAdmin      = "TENANT_RECOVERY_ADMIN"
	ErrorTenantResourceNotFound   = "TENANT_RESOURCE_NOT_FOUND"
	ErrorQuotaExceeded            = messages.ErrorQuotaExceeded
)
