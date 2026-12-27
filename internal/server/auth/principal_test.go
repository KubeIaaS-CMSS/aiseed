package auth

import "testing"

func TestTenantRoleAllowsUsesTenantHierarchyOnly(t *testing.T) {
	tests := []struct {
		actual, required string
		want             bool
	}{
		{TenantRoleViewer, TenantRoleViewer, true},
		{TenantRoleViewer, TenantRoleOperator, false},
		{TenantRoleOperator, TenantRoleViewer, true},
		{TenantRoleOperator, TenantRoleAdmin, false},
		{TenantRoleAdmin, TenantRoleOperator, true},
		{"admin", TenantRoleAdmin, false},
		{"", TenantRoleViewer, false},
		{TenantRoleAdmin, "unknown", false},
	}
	for _, tt := range tests {
		t.Run(tt.actual+"_"+tt.required, func(t *testing.T) {
			if got := TenantRoleAllows(tt.actual, tt.required); got != tt.want {
				t.Fatalf("TenantRoleAllows(%q, %q) = %v, want %v", tt.actual, tt.required, got, tt.want)
			}
		})
	}
}

func TestPrincipalCarriesSeparatePlatformAndTenantRoles(t *testing.T) {
	p := Principal{Role: "admin", TenantRole: TenantRoleViewer}
	if !IsPlatformAdmin(p.Role) {
		t.Fatal("platform role was lost")
	}
	if TenantRoleAllows(p.TenantRole, TenantRoleAdmin) {
		t.Fatal("tenant viewer unexpectedly gained tenant admin permissions")
	}
}
