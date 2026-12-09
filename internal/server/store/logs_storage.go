package store

import (
	"encoding/json"
	"errors"
	"fmt"
)

// LogsStorage is the log storage setting (ADR 0086): the VictoriaLogs
// instance every log line is written to and every log read is answered
// from — endpoint and the headers its insert endpoint needs. There is no
// enabled switch: VictoriaLogs is the only log store, so a missing row
// means "use the deployment default (server.yaml)", never "off". Header
// values are secrets (tokens): they are encrypted with the platform
// secretbox at rest and only ever in the clear in this type.
type LogsStorage struct {
	// Mode is the explicit storage mode (ADR 0087): "local" uses the
	// bundled child process, "external" uses Endpoint. Empty is a legacy
	// row and callers infer the mode from Endpoint and server.yaml.
	Mode     string
	Endpoint string
	Headers  []TelemetryHeader
}

// logsStorageValue is the setting's JSON (SettingLogsStorage): the same
// fields, each header value as secretbox ciphertext.
type logsStorageValue struct {
	Mode     string                 `json:"mode,omitempty"`
	Endpoint string                 `json:"endpoint"`
	Headers  []telemetryHeaderValue `json:"headers,omitempty"`
}

// LogsStorage returns the stored setting with header values decrypted;
// no row is the zero setting (the deployment default applies). A value that
// does not parse or decrypt is an error, not a silent default: the operator
// saved an endpoint and should hear why it is not running.
func (s *Store) LogsStorage() (LogsStorage, error) {
	raw := s.GetSetting(SettingLogsStorage)
	if raw == "" {
		return LogsStorage{}, nil
	}
	var v logsStorageValue
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return LogsStorage{}, fmt.Errorf("logs storage setting: %w", err)
	}
	out := LogsStorage{Mode: v.Mode, Endpoint: v.Endpoint}
	for _, h := range v.Headers {
		if s.secretbox == nil {
			return LogsStorage{}, errors.New("logs storage setting: header decryption is not configured")
		}
		plain, err := s.secretbox.Decrypt(h.ValueCipher)
		if err != nil {
			return LogsStorage{}, fmt.Errorf("logs storage header %q: %w", h.Name, err)
		}
		out.Headers = append(out.Headers, TelemetryHeader{Name: h.Name, Value: string(plain)})
	}
	return out, nil
}

// SetLogsStorage replaces the setting, encrypting the header values.
// Validation is the caller's (the logs storage service knows what a valid
// endpoint is).
func (s *Store) SetLogsStorage(m LogsStorage) error {
	v := logsStorageValue{Mode: m.Mode, Endpoint: m.Endpoint}
	for _, h := range m.Headers {
		if s.secretbox == nil {
			return errors.New("logs storage header encryption is not configured")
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
	return s.SetSetting(SettingLogsStorage, string(b))
}
