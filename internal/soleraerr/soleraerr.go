// Package soleraerr defines the typed sentinel errors callers branch on.
//
// Every error path in the engine wraps one of these sentinels with %w, so a
// caller can classify a failure with errors.Is while keeping the underlying
// cause in the chain. The server maps them onto protocol responses and metrics
// (see docs/ERRORS.md).
package soleraerr

import "errors"

var (
	// ErrBackpressure means the engine is at a bounded limit (DRAM pool or
	// segment quota) and the producer must retry later. No record was dropped.
	ErrBackpressure = errors.New("solera: backpressure")
	// ErrCheckpointCorrupt means a checkpoint failed integrity verification.
	ErrCheckpointCorrupt = errors.New("solera: checkpoint corrupt")
	// ErrSchemaIncompatible means a record, checkpoint or request uses a format
	// version or flag this reader cannot safely interpret.
	ErrSchemaIncompatible = errors.New("solera: schema incompatible")
	// ErrResourceExhausted means a configured resource limit (memory, disk)
	// was breached and the operation was refused rather than degraded.
	ErrResourceExhausted = errors.New("solera: resource exhausted")
	// ErrDLQFull means the dead-letter queue reached its configured bound; the
	// caller must drain it before more failed records can be quarantined.
	ErrDLQFull = errors.New("solera: dead-letter queue full")
	// ErrTransformFailed is reserved for caller-supplied record transforms;
	// the engine itself has no transform stage (see docs/PURITY.md).
	ErrTransformFailed = errors.New("solera: transform failed")
)
