package gpu

import "aiseed.ai/aiseed/internal/proto"

// RuntimeInjection refuses MetaX workloads because selector semantics have
// not been verified for container runtimes.
func (p *MetaXProber) RuntimeInjection(indexes []int) RuntimeInjection {
	if len(indexes) == 0 {
		return RuntimeInjection{}
	}
	return rejectedInjection(proto.RuntimeFailure{Code: proto.ErrorAcceleratorRuntimeUnsupported, Vendor: p.Vendor()}, "MetaX container device selector semantics are not verified")
}
