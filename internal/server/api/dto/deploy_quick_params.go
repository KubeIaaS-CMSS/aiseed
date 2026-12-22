package dto

import (
	"bytes"
	"encoding/json"
)

// DeployQuickParams retains JSON number tokens for the chat template object.
// Other deployment parameters keep the ordinary map decoding contract.
type DeployQuickParams map[string]any

func (p *DeployQuickParams) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		*p = nil
		return nil
	}
	if *p == nil {
		*p = make(DeployQuickParams, len(fields))
	}
	for key, raw := range fields {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(raw))
		if key == "default_chat_template_kwargs" {
			decoder.UseNumber()
		}
		if err := decoder.Decode(&value); err != nil {
			return err
		}
		(*p)[key] = value
	}
	return nil
}
