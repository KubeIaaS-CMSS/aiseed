package uxrecord

// RejectionStage is where the gateway refused a request before it picked a
// target. Once a target is selected, failures belong to the forwarded request.
type RejectionStage uint8

const (
	// RejectionAuthentication is the API-key check.
	RejectionAuthentication RejectionStage = 0
	// RejectionPriority is the priority-class binding.
	RejectionPriority RejectionStage = 1
	// RejectionRequestInput is reading enough of the request to route it.
	RejectionRequestInput RejectionStage = 2
	// RejectionRouting is selecting a deployment and instance.
	RejectionRouting RejectionStage = 3
	// RejectionAdmission is the per-token concurrency or RPM limit.
	RejectionAdmission RejectionStage = 4
)

// String is the stage's wire name.
func (s RejectionStage) String() string {
	switch s {
	case RejectionAuthentication:
		return "authentication"
	case RejectionPriority:
		return "priority"
	case RejectionRequestInput:
		return "request_input"
	case RejectionRouting:
		return "routing"
	case RejectionAdmission:
		return "admission"
	}
	return ""
}

// Rejection is a request the gateway refused before routing it. It carries no
// request body and no target: those either do not exist yet or are not part of
// the refusal. APIKeyID and UserID are zero when authentication failed.
type Rejection struct {
	ID         string
	ReceivedMS int64
	Path       string
	Stage      RejectionStage
	Code       string
	Status     int
	APIKeyID   uint
	UserID     uint
	Source     Source
	Weight     int32
}
