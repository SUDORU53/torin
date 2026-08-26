// Package core contains shared kernel types used across TORIN subsystems:
// domain error sentinels, identifiers and (as phases progress) normalized
// event types and storage ports.
package core

import "errors"

// Sentinel errors shared by all subsystems. Wrap them with %w to preserve
// errors.Is/As semantics across package boundaries.
var (
	// ErrNotFound indicates a requested entity does not exist.
	ErrNotFound = errors.New("not found")

	// ErrConflict indicates an idempotency or uniqueness violation.
	ErrConflict = errors.New("conflict")

	// ErrInvalid indicates caller-supplied input failed validation.
	ErrInvalid = errors.New("invalid input")

	// ErrUnavailable indicates a required dependency cannot be reached.
	ErrUnavailable = errors.New("dependency unavailable")

	// ErrShed indicates work was dropped due to backpressure policy.
	ErrShed = errors.New("work shed under backpressure")
)
