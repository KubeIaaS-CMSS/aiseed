// Package nodeenroll is the agent side of the shared node enrollment token:
// it keeps the identity a host got from the server and trades the installation
// token for one on every start.
package nodeenroll

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aiseed.ai/aiseed/internal/agent/hostident"
)

// IdentityFile is where an enrolled agent keeps its node identity, under the
// state directory so a reinstall of the binary keeps the same node.
const IdentityFile = "node-enroll.json"

const enrollRefusedCode = "NODE_ENROLL_REFUSED"

// SystemUUID reads the machine's firmware UUID, as conn's hello does. A
// variable so tests run against a chosen machine identity.
var SystemUUID = hostident.SystemUUID

// ReasonAlreadyEnrolled is the server's reason when this host's UUID already
// has a node: the shared token never hands out an existing node's credential
// again, so the agent keeps the identity it saved and does not ask again.
const ReasonAlreadyEnrolled = "already_enrolled"

// Identity is what the server gave this host.
type Identity struct {
	NodeUUID  string `json:"node_uuid"`
	NodeToken string `json:"node_token"`
	// HostSystemUUID is the machine the identity was saved on, when it could
	// be read. A state directory copied to another machine carries this value
	// with it, and a host that reads a different one is not the node this
	// identity belongs to: enrolling as it would put two machines on one
	// node's credential.
	HostSystemUUID string `json:"host_system_uuid,omitempty"`
}

// NewUUID returns the identifier a fresh host sends to enroll. The server
// uses it to give the host the same node after a reinstall.
func NewUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// ReadIdentity reads the saved identity; a missing or corrupt file returns a
// zero Identity and an error.
func ReadIdentity(stateDir string) (Identity, error) {
	raw, err := os.ReadFile(filepath.Join(stateDir, IdentityFile))
	if err != nil {
		return Identity{}, err
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil || id.NodeUUID == "" || id.NodeToken == "" {
		return Identity{}, fmt.Errorf("%s is not a node identity", IdentityFile)
	}
	return id, nil
}

// FromAnotherHost reports whether the identity in stateDir was saved on a
// machine whose system UUID stateDir's now reads differs from. Both values
// being empty — the file predates the field, or neither machine reports one
// (a non-root agent, a host without SMBIOS) — is not another host: nothing
// says it is, and refusing to start would break agents that cannot read it.
func FromAnotherHost(stateDir string) bool {
	id, err := ReadIdentity(stateDir)
	if err != nil {
		return false
	}
	saved, here := id.HostSystemUUID, SystemUUID()
	return saved != "" && here != "" && saved != here
}

// ForgetIdentity removes the saved identity, so the next Enroll asks for a
// node of its own instead of answering as the one this file names.
func ForgetIdentity(stateDir string) error {
	if err := os.Remove(filepath.Join(stateDir, IdentityFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeIdentity(stateDir string, id Identity) error {
	raw, err := json.Marshal(id)
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, IdentityFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Refusal is the server's answer to an enrollment token it will not accept.
type Refusal struct {
	Reason  string
	Message string
}

func (e *Refusal) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "the server refused this node's enrollment: " + e.Reason
}

// AlreadyEnrolled reports whether err is the server refusing because this
// host's UUID already has a node. The saved identity stays the agent's
// credential; asking again would only ever be refused the same way.
func AlreadyEnrolled(err error) bool {
	var refusal *Refusal
	return errors.As(err, &refusal) && refusal.Reason == ReasonAlreadyEnrolled
}

func parseRefusal(raw []byte) error {
	var body struct {
		Error  string `json:"error"`
		Code   string `json:"code"`
		Params struct {
			Reason string `json:"reason"`
		} `json:"params"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || body.Code != enrollRefusedCode {
		return errors.New("the server refused this node's enrollment: " + strings.TrimSpace(string(raw)))
	}
	return &Refusal{Reason: body.Params.Reason, Message: body.Error}
}

// Enroll trades the shared token for this host's node token, using the UUID
// in stateDir when it has one. A host the server has never seen gets a node
// token and keeps it in stateDir, so a reinstall of the binary comes back as
// the same node. A UUID the server already knows is refused without a
// credential (see AlreadyEnrolled) — unless the machine's system UUID names
// the machine the node's row holds (ADR 0088 decision 5): the request also
// carries it, so a host whose credential died on its own row (a rotated node
// token) takes its node back instead of waiting for an administrator.
func Enroll(ctx context.Context, httpc *http.Client, serverURL, enrollToken, name, stateDir string) (Identity, error) {
	saved, savedErr := ReadIdentity(stateDir)
	nodeUUID := saved.NodeUUID
	if nodeUUID == "" {
		nodeUUID = NewUUID()
		if nodeUUID == "" {
			return Identity{}, errors.New("generate a node UUID")
		}
	}
	if strings.TrimSpace(name) == "" {
		name, _ = os.Hostname()
	}
	request := map[string]string{
		"token":      enrollToken,
		"node_uuid":  nodeUUID,
		"name":       name,
		"server_url": serverURL,
	}
	// The machine's own proof; omitted where it cannot be read (a non-root
	// agent, a host without SMBIOS), which the server answers the old way.
	if uuid := SystemUUID(); uuid != "" {
		request["host_system_uuid"] = uuid
	}
	body, err := json.Marshal(request)
	if err != nil {
		return Identity{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(strings.TrimSpace(serverURL), "/")+"/api/v1/nodes/enroll", bytes.NewReader(body))
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if httpc == nil {
		httpc = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := httpc.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("enroll with %s: %w", serverURL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusConflict {
		return Identity{}, parseRefusal(raw)
	}
	if resp.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("enroll with %s: HTTP %d: %s", serverURL, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil || id.NodeUUID == "" || id.NodeToken == "" {
		return Identity{}, fmt.Errorf("enroll with %s: unexpected answer %q", serverURL, raw)
	}
	if id != saved || savedErr != nil {
		id.HostSystemUUID = SystemUUID()
		if err := writeIdentity(stateDir, id); err != nil {
			return Identity{}, fmt.Errorf("save node identity: %w", err)
		}
	}
	return id, nil
}
