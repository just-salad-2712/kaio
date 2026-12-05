// Package errs defines coded engine errors (spec 200). Codes are part of
// KAIO's stable output contract, like the validation codes of spec 100.
package errs

import (
	"errors"
	"fmt"
)

// Code identifies a class of engine error.
type Code string

// Engine error codes.
const (
	// EArtifactDigest: a downloaded chart does not match the compat-matrix digest.
	EArtifactDigest Code = "E_ARTIFACT_DIGEST"
	// EImageUnpinned: a rendered manifest deploys an image the compat matrix
	// does not pin by digest.
	EImageUnpinned Code = "E_IMAGE_UNPINNED"
	// ELocked: another apply holds the apply lock.
	ELocked Code = "E_LOCKED"
	// EPlanStale: the cluster changed after the plan was created.
	EPlanStale Code = "E_PLAN_STALE"
	// EForeignRelease: a release of an addon exists but is not managed by KAIO.
	EForeignRelease Code = "E_FOREIGN_RELEASE"
	// EApplyFailed: an addon failed to install or upgrade.
	EApplyFailed Code = "E_APPLY_FAILED"
	// EKAIODowngrade: the installation record was written by a newer KAIO minor.
	EKAIODowngrade Code = "E_KAIO_DOWNGRADE"
	// EGitOpsMode: a writing command ran with delivery.mode gitops (spec 210).
	EGitOpsMode Code = "E_GITOPS_MODE"
	// ESecretInOutput: rendered output matches a secret rule (spec 210 §4.5).
	ESecretInOutput Code = "E_SECRET_IN_OUTPUT"
	// ERenderSecret: a chart would render a Secret with generated data
	// (spec 210 §4.5).
	ERenderSecret Code = "E_RENDER_SECRET"
)

// Error is an engine error with a stable code and a hint. Messages never
// contain Secret data.
type Error struct {
	Code    Code
	Message string
	Hint    string
	Err     error
}

func (e *Error) Error() string {
	s := string(e.Code) + ": " + e.Message
	if e.Err != nil {
		s += ": " + e.Err.Error()
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// New returns a coded error.
func New(code Code, hint, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Hint: hint}
}

// CodeOf returns the code of the first coded error in err's chain, or "".
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}
