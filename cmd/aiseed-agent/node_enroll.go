package main

import (
	"context"
	"fmt"
	"log/slog"

	"aiseed.ai/aiseed/internal/agent/app"
	"aiseed.ai/aiseed/internal/agent/hostident"
	"aiseed.ai/aiseed/internal/agent/nodeenroll"
	"aiseed.ai/aiseed/internal/agentconf"
)

// nodeenrollSystemUUID reads the machine's firmware UUID for the cloned
// state directory check. A variable so tests run on a chosen machine.
var nodeenrollSystemUUID = hostident.SystemUUID

// nodeenrollFromAnotherHost reads the saved identity through the machine
// reader above, so a test can state which machine is asking.
func nodeenrollFromAnotherHost(stateDir string) bool {
	prev := nodeenroll.SystemUUID
	nodeenroll.SystemUUID = nodeenrollSystemUUID
	defer func() { nodeenroll.SystemUUID = prev }()
	return nodeenroll.FromAnotherHost(stateDir)
}

// nodeEnrollAcquireToken turns the shared enrollment token in conf into this
// host's own node token before the agent connects. The saved identity lets a
// host that already enrolled keep running when the server cannot be reached
// at startup, and when the server answers that this UUID already has a node:
// the shared token never re-issues a node's credential, so the saved one is
// the only one this host has. A refusal that is not about an existing node
// stops a new host from joining.
func nodeEnrollAcquireToken(log *slog.Logger, conf *agentconf.Config, cfg *app.Config, stateDir string) error {
	if conf.Token != "" || conf.EnrollToken == "" {
		return nil
	}
	// A state directory copied from another machine (a cloned image, a
	// restored snapshot) carries the identity file with it, and answering as
	// that node puts two machines on one credential: each agent takes the
	// node from the other every few seconds. A different system UUID says
	// this is a copy; the host enrolls as a node of its own.
	if nodeenrollFromAnotherHost(stateDir) {
		if err := nodeenroll.ForgetIdentity(stateDir); err != nil {
			return fmt.Errorf("drop the identity of a copied state directory: %w", err)
		}
		log.Warn("this state directory holds another machine's node identity; enrolling this host as a node of its own",
			"state_dir", stateDir)
	}
	enrollToken, serverURL := conf.EnrollToken, conf.Server
	id, err := nodeenroll.Enroll(context.Background(), nil, serverURL, enrollToken, "", stateDir)
	if err != nil {
		saved, savedErr := nodeenroll.ReadIdentity(stateDir)
		if savedErr != nil || saved.NodeToken == "" {
			return err
		}
		if nodeenroll.AlreadyEnrolled(err) {
			log.Info("this host is already enrolled; using the saved node identity", "uuid", saved.NodeUUID)
		} else {
			log.Warn("enrollment unavailable; using the saved node identity", "err", err, "uuid", saved.NodeUUID)
		}
		id = saved
	}
	conf.Token = id.NodeToken
	conf.EnrollToken = ""
	// The hub rejects a node token the server forgot (bad_token). Enrolling
	// again gives a host the server has never seen its node back; a host the
	// server still knows is refused (already_enrolled), and no hook is
	// installed then: asking again could only be refused the same way, and
	// recovering a lost node token needs an administrator.
	if nodeenroll.AlreadyEnrolled(err) {
		return nil
	}
	cfg.Reenroll = func(ctx context.Context) (string, error) {
		next, err := nodeenroll.Enroll(ctx, nil, serverURL, enrollToken, "", stateDir)
		if err != nil {
			if nodeenroll.AlreadyEnrolled(err) {
				return "", fmt.Errorf("the server still has this host's node but not its token; an administrator must delete the node or regenerate its token: %w", err)
			}
			return "", err
		}
		return next.NodeToken, nil
	}
	return nil
}
