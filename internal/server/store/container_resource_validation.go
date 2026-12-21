package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"aiseed.ai/aiseed/internal/server/messages"
)

// InvalidSettingError names the setting whose typed value cannot be read.
func InvalidSettingError(key SettingKey, cause error) error {
	text := fmt.Sprintf("setting %q is not valid JSON", key)
	if cause != nil {
		text = fmt.Sprintf("setting %q holds no valid value: %v", key, cause)
	}
	return messages.WrapProductError(messages.ErrorSettingJSONInvalid, text, map[string]any{"setting": string(key)}, cause)
}

func IsInvalidSetting(err error) bool {
	var product *messages.ProductError
	return errors.As(err, &product) && product.Code() == messages.ErrorSettingJSONInvalid
}

func isJSONNull(raw string) bool { return strings.TrimSpace(raw) == "null" }

// CheckSettingValue validates the container policy with its reader's decoder.
// Internal SetSetting remains available to migrations and corruption fixtures;
// authenticated writes call this before storing the policy.
func CheckSettingValue(key SettingKey, raw string) error {
	if !json.Valid([]byte(raw)) {
		return InvalidSettingError(key, nil)
	}
	if key == SettingBenchmarkQueue {
		_, err := decodeBenchmarkQueuePolicy(raw)
		if err != nil {
			return InvalidSettingError(key, err)
		}
		return nil
	}
	if key == SettingContainerResources {
		if _, err := decodeContainerResourcePolicy(raw); err != nil {
			return InvalidSettingError(key, err)
		}
	}
	return nil
}
