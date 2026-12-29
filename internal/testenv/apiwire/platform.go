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
	return authorizePlatformOperation(client, base, session, action, reason, uuid, mutation)
}

// AuthorizePlatformOperation obtains an application-wide platform proof.
func AuthorizePlatformOperation(client *http.Client, base, session, action, reason string, mutation *http.Request) error {
	return authorizePlatformOperation(client, base, session, action, reason, "", mutation)
}

func authorizePlatformOperation(client *http.Client, base, session, action, reason, uuid string, mutation *http.Request) error {
	payload := map[string]string{"action": action, "reason": reason}
	if uuid != "" {
		payload["target_node_uuid"] = uuid
	}
	data, err := json.Marshal(payload)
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
		return fmt.Errorf("issue %s capability: %s", action, res.Status)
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
	mutation.Header.Set("X-Aiseed-Access-Reason", reason)
	mutation.Header.Set("X-Correlation-ID", "process-node-operation")
	return nil
}
