package store

import (
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	sqlite3 "modernc.org/sqlite/lib"

	"aiseed.ai/aiseed/internal/proto"
	"aiseed.ai/aiseed/internal/server/auth"
)

// ErrNodeEnrollTokenInvalid means the shared enrollment token is absent,
// revoked, or does not match the one this installation holds.
var ErrNodeEnrollTokenInvalid = errors.New("node enrollment token is unknown or revoked")

// ErrNodeEnrollInvalid names a malformed enrollment request.
var ErrNodeEnrollInvalid = errors.New("invalid node enrollment")

// ErrNodeAlreadyEnrolled means this UUID already has a node. The shared token
// never hands out an existing node's credential again: node UUIDs are visible
// to every signed-in user, so a token that could mint them would be a master
// key over every node's long-term credential. Recovering a lost node token
// needs an administrator (delete the node, or regenerate its token).
var ErrNodeAlreadyEnrolled = errors.New("this node is already enrolled")

// NodeEnrollment is the admin-facing status of the shared node enrollment
// token. The token itself is shown only when it is created or rotated.
type NodeEnrollment struct {
	Enabled     bool       `json:"enabled"`
	TokenPrefix string     `json:"token_prefix,omitempty"`
	CreatedAt   *time.Time `json:"created_at,omitempty"`
}

type nodeEnrollmentValue struct {
	TokenHash   string    `json:"token_hash"`
	TokenPrefix string    `json:"token_prefix"`
	CreatedAt   time.Time `json:"created_at"`
}

func readNodeEnrollment(tx *gorm.DB) (nodeEnrollmentValue, error) {
	var st Setting
	if err := tx.First(&st, "key = ?", string(SettingNodeEnrollment)).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nodeEnrollmentValue{}, nil
		}
		return nodeEnrollmentValue{}, err
	}
	if strings.TrimSpace(st.Value) == "" {
		return nodeEnrollmentValue{}, nil
	}
	var value nodeEnrollmentValue
	if err := json.Unmarshal([]byte(st.Value), &value); err != nil {
		return nodeEnrollmentValue{}, fmt.Errorf("parse node enrollment token: %w", err)
	}
	return value, nil
}

func nodeEnrollmentView(value nodeEnrollmentValue) NodeEnrollment {
	if value.TokenHash == "" {
		return NodeEnrollment{}
	}
	created := value.CreatedAt.UTC()
	return NodeEnrollment{Enabled: true, TokenPrefix: value.TokenPrefix, CreatedAt: &created}
}

// NodeEnrollmentStatus reports whether nodes can self-register, without
// revealing the token.
func (s *Store) NodeEnrollmentStatus() (NodeEnrollment, error) {
	value, err := readNodeEnrollment(s.db)
	if err != nil {
		return NodeEnrollment{}, err
	}
	return nodeEnrollmentView(value), nil
}

// RotateNodeEnrollment creates the shared enrollment token, or replaces an
// existing one. Nodes already enrolled keep their own node tokens; only new
// nodes need the new value.
func (s *Store) RotateNodeEnrollment() (string, NodeEnrollment, error) {
	token := auth.NewToken(24)
	if token == "" {
		return "", NodeEnrollment{}, errors.New("generate node enrollment token")
	}
	value := nodeEnrollmentValue{
		TokenHash:   HashToken(token),
		TokenPrefix: token[:8],
		CreatedAt:   time.Now().UTC(),
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return "", NodeEnrollment{}, err
	}
	if err := s.SetSetting(SettingNodeEnrollment, string(raw)); err != nil {
		return "", NodeEnrollment{}, err
	}
	return token, nodeEnrollmentView(value), nil
}

// RevokeNodeEnrollment stops new nodes from joining with the shared token.
func (s *Store) RevokeNodeEnrollment() error {
	return s.DeleteSetting(SettingNodeEnrollment)
}

// EnrollNode trades the shared enrollment token for this node's own token.
// The caller supplies a stable UUID from its state directory: a UUID the
// server has never seen creates a node, while a UUID that already has one is
// refused with ErrNodeAlreadyEnrolled and no credential — unless the request
// carries the machine's system UUID and it names the machine the node's row
// was last seen on: that is the one proof of "this host itself" the server
// accepts (ADR 0088 decision 5), and it re-issues the node's own credential
// to the machine that earned it. The shared token is checked first, so a
// rotated or revoked token fails every request alike, whoever sends it.
func (s *Store) EnrollNode(token, nodeUUID, name, serverURL, hostSystemUUID string) (*Node, error) {
	nodeUUID = normalizeEnrollNodeUUID(nodeUUID)
	name = strings.TrimSpace(name)
	serverURL = strings.TrimSpace(serverURL)
	hostSystemUUID = proto.NormalizeHostSystemUUID(hostSystemUUID)
	if nodeUUID == "" {
		return nil, fmt.Errorf("%w: the node UUID must be 32 hex characters", ErrNodeEnrollInvalid)
	}
	// The name lands in the UI and the audit log, and this route has no
	// signed-in user behind it: apply the text rules of the management API
	// (valid UTF-8, no control characters, the store's 255-byte limit).
	if !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return nil, fmt.Errorf("%w: name must contain valid text without control characters", ErrNodeEnrollInvalid)
	}
	if name == "" {
		return nil, fmt.Errorf("%w: name is required", ErrNodeEnrollInvalid)
	}
	if len(name) > 255 || len(serverURL) > 512 {
		return nil, fmt.Errorf("%w: name or server_url is too long", ErrNodeEnrollInvalid)
	}
	if serverURL == "" {
		return nil, fmt.Errorf("%w: server_url is required", ErrNodeEnrollInvalid)
	}
	var node Node
	err := s.db.Transaction(func(tx *gorm.DB) error {
		value, err := readNodeEnrollment(tx)
		if err != nil {
			return err
		}
		if value.TokenHash == "" {
			return ErrNodeEnrollTokenInvalid
		}
		got := HashToken(strings.TrimSpace(token))
		if subtle.ConstantTimeCompare([]byte(got), []byte(value.TokenHash)) != 1 {
			return ErrNodeEnrollTokenInvalid
		}
		var existing Node
		switch err := tx.Where("uuid = ?", nodeUUID).First(&existing).Error; {
		case err == nil:
			// The machine proof is the only key this exception answers to:
			// both sides known and equal is the host whose identity the row
			// holds; anything else — no proof, an unreadable one, or another
			// machine's — keeps the refusal (decision 12's server side for
			// an agent predating the client check, or a copied state dir).
			if hostSystemUUID == "" || existing.HostSystemUUID == "" || hostSystemUUID != existing.HostSystemUUID {
				return ErrNodeAlreadyEnrolled
			}
			if token, ok := existing.PlaintextToken(); ok {
				node = existing
				node.Token = token
				return nil
			}
			// The row predates keeping plaintext (its Token column is a
			// placeholder): reissue as the admin-only regenerate does, so
			// the machine can actually reconnect with what it got back.
			nodeToken := auth.NewToken(24)
			if nodeToken == "" {
				return errors.New("generate node token")
			}
			if err := tx.Model(&Node{}).Where("id = ?", existing.ID).Updates(map[string]any{
				"token": nodeToken, "token_hash": HashToken(nodeToken),
			}).Error; err != nil {
				return err
			}
			node = existing
			node.Token, node.TokenHash = nodeToken, HashToken(nodeToken)
			return nil
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		}
		nodeToken := auth.NewToken(24)
		if nodeToken == "" {
			return errors.New("generate node token")
		}
		node = Node{
			UUID:        nodeUUID,
			Name:        name,
			Token:       nodeToken,
			TokenHash:   HashToken(nodeToken),
			State:       NodeStateConnecting,
			ConnectMode: agentDialMode,
			ServerURL:   strings.TrimRight(serverURL, "/"),
			// Enroll is the one place that sees the UUID and the machine
			// together: record the proof now, not at the first connection,
			// so the node carries it from the moment it exists.
			HostSystemUUID: hostSystemUUID,
		}
		if err := s.insertNodeTx(tx, &node); err != nil {
			// Two hosts sharing a state directory (a copied one) can pass
			// the UUID check in the same instant and lose the insert race;
			// the loser is the same "already enrolled" the winner's twin
			// would have been told.
			var coded interface{ Code() int }
			if errors.As(err, &coded) && coded.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
				// The UUID is the only unique value this transaction
				// generates: the token is fresh from crypto/rand. A
				// collision there is not this error's business.
				return fmt.Errorf("%w (uuid %s)", ErrNodeAlreadyEnrolled, nodeUUID)
			}
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.publishNode(node.UUID, "pending")
	s.publishNodeFleet(node.ID, NodeInserted)
	return &node, nil
}

const agentDialMode = "agent_dial"

func normalizeEnrollNodeUUID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if len(value) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(value); err != nil {
		return ""
	}
	return value
}
