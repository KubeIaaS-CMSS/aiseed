package provider

import (
	"context"
	"errors"
	"fmt"
	"sort"

	"aiseed.ai/aiseed/internal/server/provision"
	"aiseed.ai/aiseed/internal/server/store"
)

// DriverFactory optionally constructs a driver with application-owned
// dependencies. The registered prototype must not retain these dependencies:
// multiple servers in one process must have independent driver state.
type DriverFactory interface {
	NewDriver(*store.Store, *Service, provision.Installer) Driver
}

// StartupRecoverer lets an application-bound driver reconcile durable
// operations whose outcome may have been lost across a process restart. The
// provider service invokes these hooks after all drivers are configured and
// before requests are served.
type StartupRecoverer interface {
	RecoverStartup(context.Context) error
}

// ConfigureDrivers binds registered drivers to this service before serving
// requests. Existing app-local overrides are preserved. Drivers without a
// factory retain their existing registration behavior.
func (s *Service) ConfigureDrivers(installer provision.Installer) {
	for _, name := range Names() {
		if _, configured := s.drivers[name]; configured {
			continue
		}
		driver, _ := Get(name)
		if factory, ok := driver.(DriverFactory); ok {
			driver = factory.NewDriver(s.store, s, installer)
		}
		s.SetDriver(driver)
	}
}

// RecoverStartup runs each configured driver's durable recovery hook. A
// provider being unavailable must not prevent other providers from recovering;
// callers receive all errors so they can log an incomplete recovery while the
// unresolved records remain protected for a later retry.
func (s *Service) RecoverStartup(ctx context.Context) error {
	var errs []error
	for _, name := range s.configuredDriverNames() {
		driver := s.drivers[name]
		recoverer, ok := driver.(StartupRecoverer)
		if !ok {
			continue
		}
		if err := recoverer.RecoverStartup(ctx); err != nil {
			errs = append(errs, fmt.Errorf("%s startup recovery: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) configuredDriverNames() []string {
	names := make([]string, 0, len(s.drivers))
	for name := range s.drivers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
