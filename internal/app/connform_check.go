package app

import (
	"errors"
	"strconv"
	"strings"

	"dgopher/internal/db"
)

// formField is a field of the connection form a refusal can point at:
// the form shows the refusal under it and puts the focus there.
// fieldNone is a refusal of no field, shown over the buttons.
type formField int

const (
	fieldNone formField = iota
	fieldHost
	fieldPort
	fieldDatabase
	fieldNodes
	fieldMaster
	fieldUser
	fieldPassword
	fieldSentinelPassword
	fieldEnvironment
	fieldName
	fieldID
	fieldColor
	fieldProject
	fieldSaveIn
	fieldIdleTx
	fieldIdleConn
	fieldKeepAlive
	fieldTimeout
	fieldTLS
	fieldFingerprint
	fieldClientCert
	fieldClientKey
	fieldSSHHost
	fieldSSHPort
	fieldSSHUser
	fieldSSHJump
	fieldSSHKey
	fieldSSHPassword
	fieldSSHSecret
	fieldProxyHost
	fieldProxyPort
	fieldProxyPassword
	fieldBefore
	fieldReadyAt
	fieldReadyWithin
	fieldAfter
	fieldStatements
)

// formError is a reason the connection form is refused, with the field it
// is about.
type formError struct {
	field formField
	err   error
}

func (e formError) Error() string { return e.err.Error() }
func (e formError) Unwrap() error { return e.err }

// fieldOf is the field err is about, fieldNone when it names none.
func fieldOf(err error) formField {
	if fe, ok := errors.AsType[formError](err); ok {
		return fe.field
	}
	return fieldNone
}

// portProblem is why a port typed in the form is refused, "" when it is
// empty, for the default, or a port.
func portProblem(text, what string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return ""
	}
	if n, err := strconv.Atoi(t); err != nil || n < 1 || n > 65535 {
		return "the " + what + " must be a number from 1 to 65535"
	}
	return ""
}

// portsProblem is why a port of the form is refused, of the fields the
// engine and the choices made show, nil for none.
func (f *connForm) portsProblem(e db.Engine) error {
	if e.IsFile() || connectionFields(e).NoHost {
		return nil
	}
	if why := portProblem(f.port, "port"); why != "" {
		return formError{fieldPort, errors.New(why)}
	}
	if f.cfg.SSH.Enabled {
		if why := portProblem(f.sshPort, "SSH port"); why != "" {
			return formError{fieldSSHPort, errors.New(why)}
		}
	}
	if f.proxy != 0 {
		if why := portProblem(f.proxyPort, "proxy port"); why != "" {
			return formError{fieldProxyPort, errors.New(why)}
		}
	}
	return nil
}

// validateForm is cfg.Validate, its error about the first field of the
// form it names.
func validateForm(cfg *db.Config) error {
	err := cfg.Validate()
	if err == nil {
		return nil
	}
	return formError{validationField(cfg, err), err}
}

// validationField is the first field, in the form's order, whose value
// cfg.Validate refuses with err: the one whose repair changes what
// Validate says. Validate names every problem in one error, so the field
// is found by trying each repair rather than by reading the text.
func validationField(cfg *db.Config, err error) formField {
	switch {
	case cfg.Engine.IsFile() && strings.TrimSpace(cfg.Database) == "":
		return fieldDatabase
	case !cfg.Engine.IsFile() && !connectionFields(cfg.Engine).NoHost && strings.TrimSpace(cfg.Host) == "":
		return fieldHost
	case strings.TrimSpace(cfg.Name) == "":
		return fieldName
	}
	for _, repair := range validationRepairs {
		c := *cfg
		field := repair(&c)
		if field == fieldNone {
			continue
		}
		if again := c.Validate(); again == nil || again.Error() != err.Error() {
			return field
		}
	}
	return fieldNone
}

// validationRepairs each set one field of a config to a value Validate
// takes, in the form's order, and return that field; fieldNone when the
// field is empty and needs no repair.
var validationRepairs = []func(c *db.Config) formField{
	func(c *db.Config) formField {
		if c.Engine.IsFile() || c.Database == "" {
			return fieldNone
		}
		c.Database = ""
		return fieldDatabase
	},
	func(c *db.Config) formField { c.Redis.Nodes = ""; return fieldNodes },
	func(c *db.Config) formField { c.Redis.Master = "master"; return fieldMaster },
	func(c *db.Config) formField { c.Port = 0; return fieldPort },
	func(c *db.Config) formField {
		if c.TLSFingerprint == "" {
			return fieldNone
		}
		c.TLSFingerprint = ""
		return fieldFingerprint
	},
	func(c *db.Config) formField { c.TLS = db.TLSVerifyFull; return fieldTLS },
	// A DuckDB server's TLS through a tunnel or proxy is pinned or off.
	func(c *db.Config) formField {
		if !connectionFields(c.Engine).CertPin {
			return fieldNone
		}
		c.TLS = db.TLSDisable
		return fieldTLS
	},
	func(c *db.Config) formField {
		c.Identity, c.IdentityRegion, c.IdentityProfile, c.ClearTextPassword = "", "", "", false
		return fieldPassword
	},
	func(c *db.Config) formField {
		field := fieldClientCert
		if c.CertFile != "" && c.KeyFile == "" {
			field = fieldClientKey
		}
		c.CertFile, c.KeyFile = "", ""
		return field
	},
	func(c *db.Config) formField {
		if strings.TrimSpace(c.SSH.Host) != "" {
			return fieldNone
		}
		c.SSH.Host = "ssh"
		return fieldSSHHost
	},
	func(c *db.Config) formField {
		if strings.TrimSpace(c.SSH.User) != "" {
			return fieldNone
		}
		c.SSH.User = "ssh"
		return fieldSSHUser
	},
	func(c *db.Config) formField { c.SSH.Port = 0; return fieldSSHPort },
	func(c *db.Config) formField { c.SSH.Jump = ""; return fieldSSHJump },
	func(c *db.Config) formField {
		if strings.TrimSpace(c.OnConnect.Before) == "" {
			c.OnConnect.KeepRunning, c.OnConnect.ReadyAt, c.OnConnect.ReadyWithin = false, "", 0
		} else {
			c.OnConnect.Before = "true"
		}
		return fieldBefore
	},
	func(c *db.Config) formField { c.OnConnect.ReadyAt = ""; return fieldReadyAt },
	func(c *db.Config) formField { c.OnConnect.ReadyWithin = 0; return fieldReadyWithin },
	func(c *db.Config) formField { c.OnConnect.After = ""; return fieldAfter },
	func(c *db.Config) formField { c.OnConnect.Statements = ""; return fieldStatements },
	func(c *db.Config) formField {
		field := fieldProxyPort
		if strings.TrimSpace(c.Proxy.Host) == "" {
			field = fieldProxyHost
		}
		c.Proxy.Host, c.Proxy.Port = "proxy", 1080
		return field
	},
}
