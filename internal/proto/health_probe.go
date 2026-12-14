package proto

// HealthProbeResponds accepts any 2xx–4xx reply from the configured health path.
const HealthProbeResponds = "responds"

// HealthAnswerReady applies the launch's explicit readiness policy.
func HealthAnswerReady(probe string, status int) bool {
	if probe == HealthProbeResponds {
		return status >= 200 && status < 500
	}
	return status == 200
}
