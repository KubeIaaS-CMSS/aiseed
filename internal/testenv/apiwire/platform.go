package apiwire

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
)

// AuthorizeNodeOperation obtains the same session-bound proof as the browser
// and attaches it to a process test's actual mutation request.
func AuthorizeNodeOperation(client *http.Client, base, session, action, uuid, reason string, mutation *http.Request) error {
	data, err := json.Marshal(map[string]string{"action": action, "target_node_uuid": uuid, "reason": reason})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(mutation.Context(), http.MethodPost, base+"/api/v1/platform/capabilities", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+session)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Correlation-ID", "process-node-capability")
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return fmt.Errorf("issue %s capability for %s: %s", action, uuid, res.Status)
	}
	var out struct {
		Capability string `json:"capability"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return err
	}
	if out.Capability == "" {
		return fmt.Errorf("issue %s capability: missing proof", action)
	}
	mutation.Header.Set("Authorization", "Bearer "+session)
	mutation.Header.Set("X-Aiseed-Platform-Capability", out.Capability)
	mutation.Header.Set("X-Correlation-ID", "process-node-operation")
	return nil
}
