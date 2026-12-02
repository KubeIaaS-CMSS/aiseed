package store

import (
	"encoding/json"
	"errors"
	"fmt"
)

// MetricsForward is where the ingested metrics batches are mirrored to
// (ADR 0084): a VictoriaMetrics instance and the headers its import
// endpoint needs. A missing row is forwarding off. Header values are
// secrets (tokens): they are encrypted with the platform secretbox at rest
// and only ever in the clear in this type.
type MetricsForward struct {
	Enabled  bool
	Endpoint string
	Headers  []TelemetryHeader
}

// metricsForwardValue is the setting's JSON (SettingMetricsForward): the
// same fields, each header value as secretbox ciphertext.
type metricsForwardValue struct {
	Enabled  bool                   `json:"enabled"`
	Endpoint string                 `json:"endpoint"`
	Headers  []telemetryHeaderValue `json:"headers,omitempty"`
}

// MetricsForward returns the stored setting with header values decrypted;
// no row is forwarding off. A value that does not parse or decrypt is an
// error, not a silent "off": the operator turned forwarding on and should
// hear why it is not running.
func (s *Store) MetricsForward() (MetricsForward, error) {
	raw := s.GetSetting(SettingMetricsForward)
	if raw == "" {
		return MetricsForward{}, nil
	}
	var v metricsForwardValue
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return MetricsForward{}, fmt.Errorf("metrics forward setting: %w", err)
	}
	out := MetricsForward{Enabled: v.Enabled, Endpoint: v.Endpoint}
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
// Validation is the caller's (the forwarder knows what a valid endpoint
// is).
func (s *Store) SetMetricsForward(m MetricsForward) error {
	v := metricsForwardValue{Enabled: m.Enabled, Endpoint: m.Endpoint}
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
