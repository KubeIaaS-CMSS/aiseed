package controller

import (
	"context"
	"errors"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/store"
)

const grantDrainTimeoutMessage = "resource grant drain timed out"

type drainingGeneration struct {
	group   string
	attempt int
	uuid    string
}

func (c *Controller) reconcileGrantDrain(ctx context.Context, dep *store.Deployment, insts []store.Instance) error {
	c.waits.Done(dep.ID)
	c.placements.set(dep, nil)
	groups := make(map[drainingGeneration][]store.Instance)
	var removing []string
	for _, in := range insts {
		if in.GrantDrainStartedAt == nil {
			continue
		}
		switch in.State {
		case proto.InstStopped:
			if _, err := c.finalizeInstanceRemoval(ctx, in, true); err != nil {
				c.q.addAfter(depKey(dep.ID), c.retryBackoff)
				return err
			}
		case proto.InstRemoving, proto.InstPendingRemoval:
			removing = append(removing, in.UUID)
		case proto.InstFailed:
			// Failed does not establish physical teardown.
			if err := c.store.TransitionInstances(dep.ID, []string{in.UUID}, []string{proto.InstFailed}, proto.InstRemoving, store.GrantDrainMessage); err != nil {
				if errors.Is(err, store.ErrStateChanged) {
					continue
				}
				return err
			}
			removing = append(removing, in.UUID)
		case proto.InstDraining:
			key := drainingGeneration{group: in.DistGroup, attempt: in.DistAttempt}
			if key.group == "" {
				key.uuid = in.UUID
			}
			groups[key] = append(groups[key], in)
		}
	}
	now := c.now()
	waiting := false
	for _, members := range groups {
		uuids := make([]string, 0, len(members))
		var timedOut []string
		ready := true
		for _, in := range members {
			uuids = append(uuids, in.UUID)
			elapsed := now.Sub(*in.GrantDrainStartedAt)
			busy := c.drainProbe != nil && c.drainProbe.InFlight(in.UUID) > 0
			if busy || elapsed < drainMin {
				ready = false
			}
			if busy && elapsed >= drainMax && in.Message != grantDrainTimeoutMessage {
				timedOut = append(timedOut, in.UUID)
			}
		}
		if !ready {
			waiting = true
			if len(timedOut) != 0 {
				err := c.store.TransitionInstances(dep.ID, timedOut, []string{proto.InstDraining}, proto.InstDraining, grantDrainTimeoutMessage)
				if err != nil && !errors.Is(err, store.ErrStateChanged) {
					return err
				}
			}
			continue
		}
		if err := c.store.TransitionInstances(dep.ID, uuids, []string{proto.InstDraining}, proto.InstRemoving, store.GrantDrainMessage); err != nil {
			if !errors.Is(err, store.ErrStateChanged) {
				return err
			}
			waiting = true
			continue
		}
		removing = append(removing, uuids...)
	}
	if waiting || len(removing) != 0 {
		c.q.addAfter(depKey(dep.ID), drainPoll)
	}
	return c.pushRemoveOnline(insts, removing)
}
