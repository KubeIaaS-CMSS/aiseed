package api

import "aiseed.ai/aiseed/internal/server/store"

// The API layer is migrating away from the concrete store package. Files that
// only need a type or an error identity take it from here instead of importing
// the store themselves, so the dependency ratchet (api_store_import_files)
// keeps falling as groups move out.
type (
	// grantRevision is a tenant's grant-validity fingerprint. Caches compare it
	// to notice grant changes even when no bus event arrives.
	grantRevision = store.GrantRevision
	// launchFactsInstance and launchFactsDeployment are the rows the launch
	// receipt projection reads.
	launchFactsInstance   = store.Instance
	launchFactsDeployment = store.Deployment
	// auditEvent is the actor stamp threaded into store writes.
	auditEvent = store.AuditEvent
)

var (
	localAccountStatuses = []string{
		store.LocalAccountActive, store.LocalAccountSuspended, store.LocalAccountLocked,
	}
	storeErrLocalAccountNameInvalid   = store.ErrLocalAccountNameInvalid
	storeErrLocalAccountStatusInvalid = store.ErrLocalAccountStatusInvalid
	storeErrTenantMembershipInactive  = store.ErrTenantMembershipInactive
	storeErrTenantSuspended           = store.ErrTenantSuspended
	storeErrNotFound                  = store.ErrNotFound
	storeErrTenantMemberExists        = store.ErrTenantMemberExists
	storeErrAuditWriteFailed          = store.ErrAuditWriteFailed
	storeErrTenantLastAdmin           = store.ErrTenantLastAdmin
)
