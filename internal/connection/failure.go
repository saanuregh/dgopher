package connection

import (
	"errors"

	"dgopher/internal/db"
	"dgopher/internal/sshtunnel"
)

// Failure is why a connection failed, as it keeps it: the error's text,
// what it means and the stage of the route it happened at, and the SSH
// host key it met, which errors.As finds. Nothing else of the error is
// kept: a driver's may hold its settings, the password among them.
type Failure struct {
	text    string
	Kind    db.ProblemKind
	Hop     db.ConnectStage
	hostKey *sshtunnel.HostKeyError
}

func (f *Failure) Error() string { return f.text }

func (f *Failure) Unwrap() error {
	if f.hostKey == nil {
		return nil
	}
	return f.hostKey
}

// failureOf is err as a connection keeps it.
func failureOf(err error) *Failure {
	f := &Failure{text: err.Error(), Kind: db.ClassifyConnectError(err), Hop: db.HopOf(err)}
	if hk, ok := errors.AsType[*sshtunnel.HostKeyError](err); ok {
		f.hostKey = hk
	}
	return f
}
