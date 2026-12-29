// Package orgchange is the tiny hook through which code that changes an organization's data (a link, a
// campaign, a member, the plan…) says so, without importing whoever reacts to it. The standalone server
// registers alerts.Touch (an instant per-organization re-check of the system alerts, docs/INBOX.md); with
// no handler registered (tests, the Lambda functions) Changed does nothing.
package orgchange

import (
	"sync/atomic"

	"github.com/gofrs/uuid"
)

var handler atomic.Pointer[func(uuid.UUID)]

// Handle registers f as the handler of Changed; nil unregisters it. f must not block.
func Handle(f func(org uuid.UUID)) {
	if f == nil {
		handler.Store(nil)
		return
	}
	handler.Store(&f)
}

// Changed reports that org's data changed. It never blocks or fails the caller; uuid.Nil is ignored.
func Changed(org uuid.UUID) {
	if org == uuid.Nil {
		return
	}
	if f := handler.Load(); f != nil {
		(*f)(org)
	}
}

// ChangedPtr is Changed for an optional organization (nil is ignored).
func ChangedPtr(org *uuid.UUID) {
	if org != nil {
		Changed(*org)
	}
}
