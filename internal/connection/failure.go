package connection

import (
	"errors"

	"dgopher/internal/db"
	"dgopher/internal/sshtunnel"
)

// Failure is why a connection failed, as it keeps it: the error's text,
// what it means and the stage of the route it happened at, the SSH host
// key it met, and an error that asks to be kept (Kept), which errors.As
// finds. Nothing else of the error is kept: a driver's may hold its
// settings, the password among them.
type Failure struct {
	text    string
	Kind    db.ProblemKind
	Hop     db.ConnectStage
	hostKey *sshtunnel.HostKeyError
	kept    error
}

// Kept is an error a Failure keeps, for what answers it, as a sign-in
// the failure asks for: it holds no secret.
type Kept interface {
	error
	KeptByFailure()
}

func (f *Failure) Error() string { return f.text }

func (f *Failure) Unwrap() []error {
	var errs []error
	if f.hostKey != nil {
		errs = append(errs, f.hostKey)
	}
	if f.kept != nil {
		errs = append(errs, f.kept)
	}
	return errs
}

// failureOf is err as a connection keeps it.
func failureOf(err error) *Failure {
	f := &Failure{text: err.Error(), Kind: db.ClassifyConnectError(err), Hop: db.HopOf(err)}
	if hk, ok := errors.AsType[*sshtunnel.HostKeyError](err); ok {
		f.hostKey = hk
	}
	if k, ok := errors.AsType[Kept](err); ok {
		f.kept = k
	}
	return f
}
