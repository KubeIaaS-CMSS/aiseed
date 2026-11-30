package api

import (
	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/messages"
)

// Slurm cluster codes (/slurm/clusters, /slurm/enroll), declared in package
// messages and, for the agent's enrollment, package proto.
const (
	ErrorSlurmClusterInvalid     = messages.ErrorSlurmClusterInvalid
	ErrorSlurmClusterNameTaken   = messages.ErrorSlurmClusterNameTaken
	ErrorSlurmClusterHasNodes    = messages.ErrorSlurmClusterHasNodes
	ErrorSlurmClusterSourceTaken = messages.ErrorSlurmClusterSourceTaken
	ErrorSlurmEnrollRefused      = proto.ErrorSlurmEnrollRefused
)
