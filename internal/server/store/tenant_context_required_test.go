package store

import (
	"errors"
	"testing"
)

func TestScopedStoreRequiresTenant(t *testing.T) {
	st := newTestStore(t)
	check := func(name string, err error) {
		t.Helper()
		if !errors.Is(err, ErrTenantContextRequired) {
			t.Errorf("%s without tenant: %v", name, err)
		}
	}
	_, err := st.GetProviderForTenant(1, 0)
	check("provider", err)
	_, err = st.ListProvidersForTenant(0)
	check("providers", err)
	_, err = st.UpdateProviderForTenant(1, 0, "other", "", "")
	check("update provider", err)
	check("delete provider", st.DeleteProviderForTenant(1, 0))
	_, err = st.ProviderInstancesForTenant(1, 0)
	check("provider instances", err)
	_, err = st.ProviderInstanceByExternalIDForTenant(1, 0, "example")
	check("external instance", err)
	_, err = st.AccountInstancesForTenant(1, 0)
	check("account instances", err)
	_, err = st.AccountInstanceCountsForTenant(0)
	check("account counts", err)
	_, err = st.GetBenchmarkRunForTenant(1, 0)
	check("benchmark", err)
	_, err = st.ListBenchmarkRunsForTenant(0)
	check("benchmarks", err)
	_, err = st.GetBenchmarkPointForTenant(1, 1, 0)
	check("point", err)
	_, err = st.ListBenchmarkPointsForTenant(1, 0)
	check("points", err)
	_, err = st.DeploymentNamesForTenant([]uint{1}, 0)
	check("names", err)
	_, err = st.GetDeploymentForTenant(1, 0)
	check("deployment", err)
	_, err = st.ListDeploymentsForTenant(0)
	check("deployments", err)
	_, err = st.DeploymentsByServedNameForTenant("chat", 0)
	check("served name", err)
	_, _, err = st.TenantQuota(0, QuotaDeployments)
	check("quota", err)
	_, err = st.FindModelArtifactForTenant(0, "acme/model", "huggingface", "", "")
	check("artifact", err)
	_, err = st.FindModelArtifactAnyRevisionForTenant(0, "acme/model", "huggingface", "", 0)
	check("any revision", err)
	_, err = st.FindModelBySourceIDForTenant(0, "acme/model", "huggingface")
	check("by source", err)
	check("deployment reservation", reserveDeploymentQuotaTx(st.DB(), &Deployment{ID: 1}))
}
