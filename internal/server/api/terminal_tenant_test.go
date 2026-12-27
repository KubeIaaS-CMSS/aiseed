package api

import (
	"context"
	"testing"

	"aiseed.ai/aiseed/internal/server/auth"
)

func TestContainerTerminalRequiresTenantOperator(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    auth.Principal
		want bool
	}{
		{name: "missing tenant", p: auth.Principal{TenantRole: auth.TenantRoleOperator}},
		{name: "viewer", p: auth.Principal{TenantID: 1, TenantRole: auth.TenantRoleViewer}},
		{name: "operator", p: auth.Principal{TenantID: 1, TenantRole: auth.TenantRoleOperator}, want: true},
		{name: "tenant admin", p: auth.Principal{TenantID: 1, TenantRole: auth.TenantRoleAdmin}, want: true},
		{name: "platform role does not bypass", p: auth.Principal{TenantID: 1, Role: "admin", TenantRole: auth.TenantRoleViewer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := auth.WithPrincipal(context.Background(), tc.p)
			if got := canOpenTenantContainerTerminal(ctx); got != tc.want {
				t.Fatalf("canOpenTenantContainerTerminal = %v, want %v", got, tc.want)
			}
		})
	}
}
