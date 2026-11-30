package cloud

import (
	"context"

	"aiseed.ai/aiseed/internal/server/provider/zstack/cloud/apiclient"
	"aiseed.ai/aiseed/internal/server/provider/zstack/cloud/facade"
	"aiseed.ai/aiseed/internal/server/provider/zstack/cloud/inventory"
)

type GPUQuery interface {
	List(context.Context) ([]inventory.GPUDevice, error)
	Get(context.Context, string) (inventory.GPUDevice, error)
}

type CPUReservationQuery interface {
	Get(context.Context, string) (inventory.CPUReservation, error)
}

type platformAccess struct {
	gpus GPUQuery
	cpu  CPUReservationQuery
}

func newAccess(client *apiclient.APIClient) platformAccess {
	return platformAccess{gpus: facade.NewGPUQuery(client), cpu: facade.NewCPUReservations(client)}
}
