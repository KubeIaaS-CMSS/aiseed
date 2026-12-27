package auth

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestPlatformCapabilityBoundedProofAndTokenSeparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signer, err := NewTokenSigner("capability-test", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		c := PlatformCapability{ActorUserID: 7, ActorTenantID: 2, SessionID: "session-hash", MembershipVersion: 3, TargetTenantID: 4, Action: PlatformTenantGrants, Reason: "capacity allocation", ExpiresAt: time.Now().Add(time.Minute).Unix()}
		proof, err := signer.SignPlatformCapability(c)
		if err != nil {
			t.Fatal(err)
		}
		got, err := signer.VerifyPlatformCapability(proof)
		if err != nil {
			t.Fatal(err)
		}
		c.IssuedAt = time.Now().Unix()
		if got != c {
			t.Fatalf("proof claims=%+v want=%+v", got, c)
		}
		if _, err := signer.VerifyPlatformCapability(proof + "x"); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("tampered proof err=%v", err)
		}
		if _, err := signer.Verify(proof); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("proof accepted as session JWT err=%v", err)
		}
		jwt, err := signer.Sign(Claims{UserID: 7, Role: "admin", TenantID: 2, SessionID: "session-hash"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := signer.VerifyPlatformCapability(jwt); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("ordinary JWT accepted as capability err=%v", err)
		}
		time.Sleep(time.Minute)
		if _, err := signer.VerifyPlatformCapability(proof); !errors.Is(err, ErrExpiredToken) {
			t.Fatalf("expired proof err=%v", err)
		}
	})
}

func TestPlatformCapabilityRejectsUnboundedOrIncompleteClaims(t *testing.T) {
	signer, err := NewTokenSigner("capability-invalid", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	base := PlatformCapability{ActorUserID: 1, ActorTenantID: 1, SessionID: "session", MembershipVersion: 1, TargetTenantID: 2, Action: PlatformTenantGrants, Reason: "capacity", ExpiresAt: time.Now().Add(time.Minute).Unix()}
	for name, mutate := range map[string]func(*PlatformCapability){
		"unknown action":  func(c *PlatformCapability) { c.Action = "arbitrary.admin" },
		"missing target":  func(c *PlatformCapability) { c.TargetTenantID = 0 },
		"catalog target":  func(c *PlatformCapability) { c.Action = PlatformTenantCatalog },
		"missing actor":   func(c *PlatformCapability) { c.ActorUserID = 0 },
		"missing tenant":  func(c *PlatformCapability) { c.ActorTenantID = 0 },
		"missing session": func(c *PlatformCapability) { c.SessionID = "" },
		"missing version": func(c *PlatformCapability) { c.MembershipVersion = 0 },
		"missing reason":  func(c *PlatformCapability) { c.Reason = " " },
		"expired":         func(c *PlatformCapability) { c.ExpiresAt = time.Now().Add(-time.Minute).Unix() },
		"long lifetime": func(c *PlatformCapability) {
			c.ExpiresAt = time.Now().Add(PlatformCapabilityLifetime + time.Minute).Unix()
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := base
			mutate(&c)
			if _, err := signer.SignPlatformCapability(c); !errors.Is(err, ErrInvalidToken) {
				t.Fatalf("invalid claims error=%v", err)
			}
		})
	}
}

func TestPlatformPeerTransferReadIsAPlatformWideCapability(t *testing.T) {
	if !ValidPlatformCapabilityTarget(PlatformPeerTransferRead, 0) {
		t.Fatal("peer transfer observation must use the explicit platform-wide target")
	}
	if ValidPlatformCapabilityTarget(PlatformPeerTransferRead, 1) {
		t.Fatal("peer transfer observation must not masquerade as a single-tenant read")
	}
}
