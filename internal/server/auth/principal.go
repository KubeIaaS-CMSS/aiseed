package auth

import "context"

// Principal is the server-authenticated request subject. Tenant scope is
// authoritative here; handlers must not replace it with body/query values.
type Principal struct {
	UserID            uint
	Username          string
	TenantID          uint
	MembershipVersion uint64
	// Role is the platform account role kept for existing platform-level
	// guards. TenantRole is the role of this account in TenantID and must be
	// used for tenant-scoped authorization.
	Role           string
	TenantRole     string
	CredentialKind string
	Capabilities   []string
	RequestID      string
}

const (
	TenantRoleViewer   = "tenant_viewer"
	TenantRoleOperator = "tenant_operator"
	TenantRoleAdmin    = "tenant_admin"
)

// TenantRoleAllows reports whether actual has the minimum tenant role needed
// for an operation. Platform account roles are deliberately not accepted here:
// cross-tenant platform operations need a separate explicit path.
func TenantRoleAllows(actual, required string) bool {
	levels := map[string]int{
		TenantRoleViewer:   1,
		TenantRoleOperator: 2,
		TenantRoleAdmin:    3,
	}
	actualLevel, actualOK := levels[actual]
	requiredLevel, requiredOK := levels[required]
	return actualOK && requiredOK && actualLevel >= requiredLevel
}

func IsPlatformAdmin(role string) bool { return role == "admin" }

type principalContextKey struct{}

func WithPrincipal(ctx context.Context, principal Principal) context.Context {
	return context.WithValue(ctx, principalContextKey{}, principal)
}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(Principal)
	return principal, ok
}
