package provider

import (
	"context"
	"errors"
	"testing"
)

type startupRecoveryDriver struct {
	serviceTestDriver
	name string
	err  error
	seen bool
}

func (d *startupRecoveryDriver) Name() string { return d.name }

func (d *startupRecoveryDriver) RecoverStartup(context.Context) error {
	d.seen = true
	return d.err
}

func TestRecoverStartupRunsConfiguredRecoverersAndJoinsErrors(t *testing.T) {
	firstErr := errors.New("first provider unavailable")
	secondErr := errors.New("second provider unavailable")
	first := &startupRecoveryDriver{serviceTestDriver: serviceTestDriver{}, name: "first", err: firstErr}
	second := &startupRecoveryDriver{serviceTestDriver: serviceTestDriver{}, name: "second", err: secondErr}
	svc := NewService(nil, nil)
	svc.SetDriver(first)
	svc.SetDriver(second)

	err := svc.RecoverStartup(t.Context())
	if !errors.Is(err, firstErr) || !errors.Is(err, secondErr) {
		t.Fatalf("startup recovery errors = %v, want both provider errors", err)
	}
	if !first.seen || !second.seen {
		t.Fatalf("startup recoverers were not both invoked: first=%v second=%v", first.seen, second.seen)
	}
}

func TestRecoverStartupIgnoresDriversWithoutRecoveryHook(t *testing.T) {
	svc := NewService(nil, nil)
	svc.SetDriver(serviceTestDriver{})
	if err := svc.RecoverStartup(t.Context()); err != nil {
		t.Fatalf("recovery without hooks = %v", err)
	}
}
