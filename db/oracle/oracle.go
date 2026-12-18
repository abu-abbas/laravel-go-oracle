// Package oracle provides an Oracle Database driver, built on go-ora, a pure
// Go client that needs no Instant Client. Register [Driver] in your
// application options to connect to oracle:// URLs:
//
//	laravel.Options{
//		Drivers: []db.Driver{oracle.Driver},
//	}
//
// The URL names the service after the host, as in
// oracle://app:secret@db.example.com:1521/FREEPDB1, and its query may set
// go-ora's options, such as SSL or CONNECT TIMEOUT. Accounts that only have
// the old 10G password verifier sign in too.
//
// Sessions run in UTC unless the URL sets timezone, such as
// ?timezone=Asia/Jakarta, and read and write dates and timestamps as
// 2006-01-02 15:04:05. Oracle stores unquoted names in uppercase, so the
// query builder quotes identifiers in uppercase, and the driver names the
// columns of a result in lowercase when Oracle folded them, as ID for id.
//
// The query builder reads and writes rows: an upsert is a merge, an insert
// that returns an id or rows reads them back through returning ... into, and
// an in list of more than 1000 values is split. The schema builder, JSON,
// vector, and full-text search return [db.ErrOracleUnsupported] until later
// stages compile them for Oracle.
package oracle

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strings"
	"syscall"

	goora "github.com/sijms/go-ora/v2"
	"github.com/sijms/go-ora/v2/configurations"
	"github.com/sijms/go-ora/v2/network"

	"go.laravel.com/db"
)

// Driver is the [db.Driver] implementation for Oracle databases.
var Driver db.Driver = driver{}

type driver struct{}

func (driver) Schemes() []string {
	return []string{"oracle"}
}

// Open reads oracle://user:password@host:1521/service. It checks the URL
// without connecting, and each new connection sets its session's time zone
// and date formats before any other statement, including [db.Config.Init].
func (driver) Open(cfg db.Config) (*sql.DB, db.Dialect, error) {
	dsn, zone, err := parse(cfg.URL)
	if err != nil {
		return nil, 0, err
	}

	init := append([]string{SessionSQL(zone)}, cfg.Init...)
	cfg.Init = init
	pool := sql.OpenDB(cfg.WrapConnector(connector{goora.NewConnector(dsn)}))
	cfg.Apply(pool)

	return pool, db.Oracle, nil
}

// parse returns the URL as go-ora reads it, without the timezone option,
// which go-ora doesn't know, and the session time zone.
func parse(rawURL string) (dsn, zone string, err error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return "", "", fmt.Errorf("db: the Oracle URL isn't valid: %w", errors.Unwrap(err))
	}
	if u.Port() == "" && u.Host != "" {
		u.Host = net.JoinHostPort(u.Hostname(), "1521")
	}
	query := u.Query()
	zone = "UTC"
	if set := query.Get("timezone"); set != "" {
		zone = set
	}
	if !validZone(zone) {
		return "", "", fmt.Errorf("db: the Oracle URL's timezone %q isn't a time zone, such as UTC, Asia/Jakarta, or +07:00", zone)
	}
	query.Del("timezone")
	u.RawQuery = query.Encode()
	dsn = u.String()

	if _, err := configurations.ParseConfig(dsn); err != nil {
		return "", "", fmt.Errorf("db: the Oracle URL isn't valid: %w", err)
	}

	return dsn, zone, nil
}

// validZone reports whether zone may be written into ALTER SESSION: a region
// name, such as Asia/Jakarta, or an offset, such as +07:00.
func validZone(zone string) bool {
	if zone == "" || len(zone) > 64 {
		return false
	}
	for _, c := range zone {
		switch {
		case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		case c == '/' || c == '_' || c == '+' || c == '-' || c == ':':
		default:
			return false
		}
	}

	return true
}

// SessionSQL returns the statement that each new connection runs first: it
// sets the session's time zone, so CURRENT_TIMESTAMP is the time that Go
// reads back, and formats dates and timestamps as Go's time layouts expect.
func SessionSQL(zone string) string {
	return "alter session set time_zone = '" + zone + "'" +
		" nls_date_format = 'YYYY-MM-DD HH24:MI:SS'" +
		" nls_timestamp_format = 'YYYY-MM-DD HH24:MI:SS.FF6'" +
		" nls_timestamp_tz_format = 'YYYY-MM-DD HH24:MI:SS.FF6 TZH:TZM'"
}

// connector wraps go-ora's connections so their rows name folded columns in
// lowercase.
type connector struct{ sqldriver.Connector }

func (c connector) Connect(ctx context.Context) (sqldriver.Conn, error) {
	c2, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	oc, ok := c2.(*goora.Connection)
	if !ok {
		return c2, nil
	}

	return &conn{oc}, nil
}

// conn is a go-ora connection whose queries return lowercased columns. The
// embedded connection supplies the rest of database/sql's interfaces, such
// as ExecContext, BeginTx, Pinger, and SessionResetter.
type conn struct{ *goora.Connection }

func (c *conn) QueryContext(ctx context.Context, query string, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	r, err := c.Connection.QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}

	return lowered(r), nil
}

func (c *conn) PrepareContext(ctx context.Context, query string) (sqldriver.Stmt, error) {
	s, err := c.Connection.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	if oraStmt, ok := s.(*goora.Stmt); ok {
		return &stmt{oraStmt}, nil
	}

	return s, nil
}

func (c *conn) Prepare(query string) (sqldriver.Stmt, error) {
	return c.PrepareContext(context.Background(), query)
}

// stmt is a go-ora statement whose queries return lowercased columns.
type stmt struct{ *goora.Stmt }

func (s *stmt) QueryContext(ctx context.Context, args []sqldriver.NamedValue) (sqldriver.Rows, error) {
	r, err := s.Stmt.QueryContext(ctx, args)
	if err != nil {
		return nil, err
	}

	return lowered(r), nil
}

func (s *stmt) Query(args []sqldriver.Value) (sqldriver.Rows, error) {
	r, err := s.Stmt.Query(args)
	if err != nil {
		return nil, err
	}

	return lowered(r), nil
}

// lowered returns r with its columns named in lowercase where Oracle folded
// them. A column whose name has a lowercase letter was quoted, as in
// select 1 as "createdAt", and keeps its name.
func lowered(r sqldriver.Rows) sqldriver.Rows {
	if ds, ok := r.(*goora.DataSet); ok {
		return &dataSet{DataSet: ds, columns: LowerColumns(ds.Columns())}
	}

	return &rows{Rows: r, columns: LowerColumns(r.Columns())}
}

// LowerColumns returns the names of columns as the application reads them:
// a name without a lowercase letter, which is how Oracle stores an unquoted
// one, in lowercase, and any other name as it is.
func LowerColumns(names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		if strings.ToUpper(name) == name {
			name = strings.ToLower(name)
		}
		out[i] = name
	}

	return out
}

// dataSet keeps go-ora's column type methods, which database/sql's
// ColumnTypes reads.
type dataSet struct {
	*goora.DataSet
	columns []string
}

func (d *dataSet) Columns() []string { return d.columns }

type rows struct {
	sqldriver.Rows
	columns []string
}

func (r *rows) Columns() []string { return r.columns }

// Code returns Oracle's error number, as in ORA-00001, or "" when err isn't
// one of Oracle's errors.
func (driver) Code(err error) string {
	if oraErr, ok := errors.AsType[*network.OracleError](err); ok {
		return fmt.Sprintf("ORA-%05d", oraErr.ErrCode)
	}

	return ""
}

func (driver) Failure(err error) db.Failure {
	if oraErr, ok := errors.AsType[*network.OracleError](err); ok {
		return failure(oraErr.ErrCode)
	}
	if refused(err) {
		return db.ConnectionFailure
	}
	if lostConnection(err) {
		return db.LostConnection
	}

	return db.OtherFailure
}

// failure classifies one of Oracle's error numbers.
func failure(code int) db.Failure {
	switch code {
	case 1: // unique constraint violated
		return db.UniqueViolation
	case 2291, 2292: // parent key not found, child record found
		return db.ForeignKeyViolation
	case 60, 8177: // deadlock, can't serialize access
		return db.Deadlock
	case 54, 30006, 4021: // resource busy with NOWAIT, WAIT timeout, DDL lock timeout
		return db.LockTimeout
	case 1722, 1830, 1840, 1841, 1843, 1847, 1858, 1861, 1438, 12899: // invalid number or date, value too large
		return db.InvalidValue
	case 2290: // check constraint violated
		return db.CheckViolation
	case 12514, 12505: // the listener doesn't know the service or SID
		return db.MissingDatabase
	case 1017, 1005, 28000, 28001, 1033, 1034, 12154, 12170, 12541, 12543, 12545, 12516, 12519, 12520, 12528, 12537, 28040, 28041:
		// Rejected credentials, a locked or expired account, a database
		// starting up or down, or an unreachable or busy listener.
		return db.ConnectionFailure
	case 28, 1012, 1089, 1092, 2396, 3113, 3114, 3135:
		// The session was killed, logged off, timed out, or lost contact.
		return db.LostConnection
	}

	return db.OtherFailure
}

// refused reports whether err is a connection that never opened, because
// nothing listened or the host couldn't be found.
func refused(err error) bool {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	_, ok := errors.AsType[*net.DNSError](err)

	return ok
}

// lostConnection reports whether err is a connection that broke while in
// use, rather than an error the server sent.
func lostConnection(err error) bool {
	return errors.Is(err, sqldriver.ErrBadConn) || errors.Is(err, network.ErrConnReset) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}
