package messages

import (
	"errors"

	"aiseed.ai/aiseed/internal/proto"
)

// Peer transfer observation and outcome codes. PEER_RELAY_BUSY lives with its
// sentinel error in error.go.
const (
	ErrorPeerTransferObservationUnavailable = "PEER_TRANSFER_OBSERVATION_UNAVAILABLE"
	ErrorPeerTransferQueryInvalid           = "PEER_TRANSFER_QUERY_INVALID"
	// ErrorPeerTransferCanceled is carried by transfer_error_code on a canceled ledger row.
	ErrorPeerTransferCanceled = "PEER_TRANSFER_CANCELED"
	// ErrorPeerDirectConnectFailed is carried by transfer_error_code on a
	// failed image copy whose source could not connect to the target and that
	// was not relayed; message holds the dial error.
	ErrorPeerDirectConnectFailed = "PEER_DIRECT_CONNECT_FAILED"
	// ErrorImageRefetchFailed is carried by transfer_error_code on a present
	// image row whose forced re-fetch failed: the node keeps the image it had,
	// and message holds why the attempt failed.
	ErrorImageRefetchFailed = "IMAGE_REFETCH_FAILED"
)

const ErrorPeerSourceUnavailable = "PEER_SOURCE_UNAVAILABLE"

// PeerRemountRefusal is a model copy attempt that one side refused because
// the storage it reads or writes was being remounted: the agent's storage
// gate answered STORAGE_REMOUNTING after waiting as long as a remount may
// take (ADR 0099 decision 2). The copy retries it once; Outcome is how the
// copy ends when the next attempt is refused too.
type PeerRemountRefusal struct {
	// Target is true when the target refused its listen, false when the
	// source refused to send.
	Target bool
	err    error
}

func (e *PeerRemountRefusal) Error() string { return e.err.Error() }
func (e *PeerRemountRefusal) Unwrap() error { return e.err }

// Outcome is the ending of a copy whose remount outlasted its retry: the
// source is unavailable (PEER_SOURCE_UNAVAILABLE), or the target's storage is
// (PEER_TARGET_STORAGE_UNAVAILABLE), with reason remounting.
func (e *PeerRemountRefusal) Outcome() *ProductError {
	code := ErrorPeerSourceUnavailable
	if e.Target {
		code = proto.ErrorPeerTargetStorageUnavailable
	}
	return WrapProductError(code, e.err.Error(), map[string]any{"reason": "remounting"}, e.err)
}

// PeerRemountRefused marks err, a model copy side's refusal, as a
// PeerRemountRefusal of the target (or the source) when it carries
// STORAGE_REMOUNTING; any other err is returned as it is.
func PeerRemountRefused(target bool, err error) error {
	var refusal *ProductError
	if !errors.As(err, &refusal) || refusal.Code() != proto.ErrorStorageRemounting {
		return err
	}
	return &PeerRemountRefusal{Target: target, err: err}
}

// PeerTransferFailureCode preserves the coded outcome of a remount refusal.
func PeerTransferFailureCode(err error) string {
	var product *ProductError
	if errors.As(err, &product) {
		return product.Code()
	}
	return ""
}
