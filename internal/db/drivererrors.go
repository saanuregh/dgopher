package db

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"net"
	"slices"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/sijms/go-ora/v3/network"
)

// connectionLost reports an error after which the connection is gone.
func connectionLost(err error) bool {
	return errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) || errors.Is(err, mysql.ErrInvalidConn) ||
		isNetError(err) || endsConnection(err)
}

// endsConnection reports an error after which the server closes the
// connection, such as pg_terminate_backend's, or Oracle's ALTER SYSTEM
// KILL SESSION's.
func endsConnection(err error) bool {
	var pe *pgconn.PgError
	var me mssql.Error
	var oe *network.OracleError
	return errors.As(err, &pe) && (pe.Severity == "FATAL" || pe.Severity == "PANIC") ||
		errors.As(err, &me) && me.Class >= 20 || // SQL Server's fatal severities close the connection
		errors.As(err, &oe) && oe.Bad() // Oracle's session killed, or its connection gone
}

func isNetError(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset") ||
		strings.Contains(msg, "EOF") && strings.Contains(msg, "unexpected")
}

// privilegeRefused reports whether the server refused a statement for
// want of a privilege.
func privilegeRefused(err error) bool {
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		return pg.Code == "42501"
	}
	var ms mssql.Error
	if errors.As(err, &ms) {
		// Permission denied on an object (229, 230), in a database (262),
		// to alter one (5011) or to restore one (3110).
		return slices.Contains([]int32{229, 230, 262, 3110, 5011}, ms.Number)
	}
	return false
}

// mysqlErrorNumber is the number of a MySQL server error, 0 for any other
// error.
func mysqlErrorNumber(err error) uint16 {
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		return me.Number
	}
	return 0
}

// conflictHint is the hint of an error that ends a transaction clashing
// with another, which may succeed run again from its start: TiDB's write
// conflict (9007), a serialization failure (SQLSTATE 40001) of
// PostgreSQL's family, as CockroachDB's retry errors, SQL Server's
// deadlock victim (1205) and snapshot update conflict (3960), and Oracle's
// deadlock (ORA-00060) and serialization failure (ORA-08177). The app
// never runs it again itself. "" for any other error.
func conflictHint(err error) string {
	var pg *pgconn.PgError
	var ms mssql.Error
	var ora *network.OracleError
	switch {
	case errors.As(err, &ora) && ora.ErrCode == 60:
		return "The statement was chosen to break a deadlock and rolled back; the rest of the transaction stays. Roll back and run it again from its start, it may succeed; DGopher never runs it again on its own."
	case errors.As(err, &ora) && ora.ErrCode == 8177:
		return "The serializable transaction clashed with another that changed the same rows. Roll back and run it again from its start, it may succeed; DGopher never runs it again on its own."
	case errors.As(err, &ms) && ms.Number == 1205:
		return "The transaction was chosen as the victim of a deadlock and rolled back. Run it again from its start, it may succeed; DGopher never runs it again on its own."
	case errors.As(err, &ms) && ms.Number == 3960:
		return "The snapshot transaction clashed with another that changed the same rows, and was rolled back. Run it again from its start, it may succeed; DGopher never runs it again on its own."
	case mysqlErrorNumber(err) == 9007:
		return "The transaction clashed with another that changed the same rows. Run again from its start, it may succeed; DGopher never runs it again on its own."
	case errors.As(err, &pg) && pg.Code == "40001":
		return "The transaction could not be serialized with others and was aborted: roll back and run it again from its start."
	}
	return ""
}
