package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/messages"
	"aiseed.ai/aiseed/internal/server/store"
)

// writeNodeEnrollmentRefused answers err with 403 and the guard's product
// error when an enrollment guard refused the node (store.AddNodeEnrollmentGuard),
// and reports whether it did.
func writeNodeEnrollmentRefused(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, store.ErrNodeEnrollmentRefused) {
		return false
	}
	writeErr(w, http.StatusForbidden, err)
	return true
}

// hideOwnRouteSettings removes settings whose credentials or bounds are only
// visible through a dedicated route. Keeping this here avoids another API
// file importing the concrete store package.
func hideOwnRouteSettings(out map[string]json.RawMessage) {
	for _, key := range []store.SettingKey{
		store.SettingTelemetryExport,
		store.SettingBranding,
		store.SettingDataRetention,
		store.SettingAuditRetention,
		store.SettingNodeEnrollment,
	} {
		delete(out, key.String())
	}
}

// writeOwnRouteSettingRefusal handles the shared node enrollment token: it is
// a credential managed by /node-enrollment, never by the generic settings row.
func writeOwnRouteSettingRefusal(w http.ResponseWriter, key string) bool {
	if key != store.SettingNodeEnrollment.String() {
		return false
	}
	writeProductError(w, http.StatusBadRequest, ErrorSettingHasOwnRoute, "node_enrollment is set through POST /api/v1/node-enrollment", map[string]any{"setting": key, "route": "/api/v1/node-enrollment"})
	return true
}

// writeNodeEnrollError maps the self-registration errors without making the
// enrollment handler import the store package. An unknown or revoked shared
// token is 403; a UUID that already has a node is 409 and carries no
// credential, because a shared token must not be able to mint one.
func writeNodeEnrollError(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, store.ErrNodeEnrollTokenInvalid):
		writeProductError(w, http.StatusForbidden, ErrorNodeEnrollRefused, err.Error(), map[string]any{"reason": "unknown_token"})
	case errors.Is(err, store.ErrNodeAlreadyEnrolled):
		writeProductError(w, http.StatusConflict, ErrorNodeEnrollRefused, err.Error(), map[string]any{"reason": "already_enrolled"})
	case errors.Is(err, store.ErrNodeEnrollmentRefused):
		writeProductError(w, http.StatusForbidden, ErrorNodeEnrollRefused, err.Error(), enrollRefusalParams(err))
	case errors.Is(err, store.ErrNodeEnrollInvalid):
		writeErr(w, http.StatusBadRequest, err)
	default:
		return false
	}
	return true
}

// nodeEnrollRefusalReason names why EnrollNode refused, for the audit log. It
// lives beside writeNodeEnrollError so the enrollment handler needs no import
// of the concrete store package.
func nodeEnrollRefusalReason(err error) string {
	switch {
	case errors.Is(err, store.ErrNodeEnrollTokenInvalid):
		return "unknown_token"
	case errors.Is(err, store.ErrNodeAlreadyEnrolled):
		return "already_enrolled"
	case errors.Is(err, store.ErrNodeEnrollmentRefused):
		return "enrollment_refused"
	case errors.Is(err, store.ErrNodeEnrollInvalid):
		return "invalid_request"
	default:
		return "error"
	}
}

// nodeEnrollmentOpen asks the enrollment guards whether a node could join
// before the caller spends anything on one (renting a machine, installing
// over SSH, applying a cluster's manifest), and answers the request itself
// when not. It is advisory: the insert asks again in its own transaction.
func (a *apiHandlers) nodeEnrollmentOpen(w http.ResponseWriter) bool {
	if a.d.Store == nil {
		return true
	}
	err := a.d.Store.CheckNodeEnrollment()
	if err == nil {
		return true
	}
	if !writeNodeEnrollmentRefused(w, err) {
		writeErr(w, http.StatusInternalServerError, err)
	}
	return false
}

// enrollRefusalParams are the params of KUBE_ENROLL_REFUSED and
// SLURM_ENROLL_REFUSED for a node an enrollment guard refused: reason
// enrollment_refused, the guard's code as refusal_code, and the guard's
// own params beside them.
func enrollRefusalParams(err error) map[string]any {
	params := map[string]any{}
	var refusal *messages.ProductError
	if errors.As(err, &refusal) {
		for key, value := range refusal.Params() {
			params[key] = value
		}
		params["refusal_code"] = refusal.Code()
	}
	params["reason"] = proto.EnrollReasonRefused
	return params
}
