package store

import (
	"encoding/json"
	"errors"
	"fmt"
)

// Explicit storage modes persisted in metrics/log settings (ADR 0087).
const (
	StorageModeLocal    = "local"
	StorageModeExternal = "external"
)

// MetricsForward is the metrics storage setting (ADR 0085): the
// VictoriaMetrics instance every ingested sample is written to and every
// monitor read is answered from — endpoint and the headers its import
// endpoint needs. There is no enabled switch: VictoriaMetrics is the only
// metrics store, so a missing row means "use the deployment default
// (server.yaml)", never "off". Header values are secrets (tokens): they are
// encrypted with the platform secretbox at rest and only ever in the clear
// in this type.
type MetricsForward struct {
	// Mode is the explicit storage mode (ADR 0087): "local" uses the
	// bundled child process, "external" uses Endpoint. Empty is a legacy
	// row and callers infer the mode from Endpoint and server.yaml.
	Mode     string
	Endpoint string
	Headers  []TelemetryHeader
}

// metricsForwardValue is the setting's JSON (SettingMetricsForward): the
// same fields, each header value as secretbox ciphertext. Enabled is the
// retired ADR 0084 switch: it is still read past (an old row carries it)
// but never written.
type metricsForwardValue struct {
	Enabled  bool                   `json:"enabled,omitempty"`
	Mode     string                 `json:"mode,omitempty"`
	Endpoint string                 `json:"endpoint"`
	Headers  []telemetryHeaderValue `json:"headers,omitempty"`
}

// MetricsForward returns the stored setting with header values decrypted;
// no row is the zero setting (the deployment default applies). A value that
// does not parse or decrypt is an error, not a silent default: the operator
// saved an endpoint and should hear why it is not running.
func (s *Store) MetricsForward() (MetricsForward, error) {
	raw := s.GetSetting(SettingMetricsForward)
	if raw == "" {
		return MetricsForward{}, nil
	}
	var v metricsForwardValue
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return MetricsForward{}, fmt.Errorf("metrics forward setting: %w", err)
	}
	out := MetricsForward{Mode: v.Mode, Endpoint: v.Endpoint}
	for _, h := range v.Headers {
		if s.secretbox == nil {
			return MetricsForward{}, errors.New("metrics forward setting: header decryption is not configured")
		}
		plain, err := s.secretbox.Decrypt(h.ValueCipher)
		if err != nil {
			return MetricsForward{}, fmt.Errorf("metrics forward header %q: %w", h.Name, err)
		}
		out.Headers = append(out.Headers, TelemetryHeader{Name: h.Name, Value: string(plain)})
	}
	return out, nil
}

// SetMetricsForward replaces the setting, encrypting the header values.
// Validation is the caller's (the metrics storage service knows what a
// valid endpoint is).
func (s *Store) SetMetricsForward(m MetricsForward) error {
	v := metricsForwardValue{Mode: m.Mode, Endpoint: m.Endpoint}
	for _, h := range m.Headers {
		if s.secretbox == nil {
			return errors.New("metrics forward header encryption is not configured")
		}
		cipher, err := s.secretbox.Encrypt([]byte(h.Value))
		if err != nil {
			return err
		}
		v.Headers = append(v.Headers, telemetryHeaderValue{Name: h.Name, ValueCipher: cipher})
	}
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.SetSetting(SettingMetricsForward, string(b))
}
