package oracle_test

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/sijms/go-ora/v2/network"

	"go.laravel.com/db"
	"go.laravel.com/db/oracle"
)

// offline opens a connection that never dials, for compiling queries.
func offline(t *testing.T) *db.DB {
	t.Helper()
	conn, err := db.Open(db.Config{URL: "oracle://app:secret@127.0.0.1:1/FREEPDB1"}, oracle.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

func TestOpenReturnsTheOracleDialect(t *testing.T) {
	conn := offline(t)
	if conn.Dialect() != db.Oracle || conn.Dialect().String() != "oracle" {
		t.Fatalf("Dialect() = %v, want oracle", conn.Dialect())
	}
}

func TestOpenRejectsABadURLWithoutDialing(t *testing.T) {
	for _, url := range []string{
		"oracle://app:secret@127.0.0.1:1521/FREEPDB1?unknown=1",
		"oracle://app:secret@127.0.0.1:1521/FREEPDB1?timezone=UTC'%20nls_language%3D'x",
	} {
		if _, err := db.Open(db.Config{URL: url}, oracle.Driver); err == nil {
			t.Errorf("Open(%q) succeeded, want an error", url)
		}
	}
}

func TestSessionSQLSetsTheZoneAndFormats(t *testing.T) {
	sql := oracle.SessionSQL("Asia/Jakarta")
	for _, want := range []string{"time_zone = 'Asia/Jakarta'", "nls_date_format = 'YYYY-MM-DD HH24:MI:SS'", "nls_timestamp_format"} {
		if !strings.Contains(sql, want) {
			t.Errorf("SessionSQL = %q, want it to contain %q", sql, want)
		}
	}
}

func TestQueriesCompileForOracle(t *testing.T) {
	conn := offline(t)
	ctx := context.Background()
	tests := []struct {
		name string
		q    *db.Query
		want string
	}{
		{"placeholders and quoting", db.Table("users").On(conn).WhereEq("email", "a").Where("votes", ">", 1),
			`select * from "USERS" where "EMAIL" = :1 and "VOTES" > :2`},
		{"limit", db.Table("users").On(conn).OrderBy("id").Limit(10),
			`select * from "USERS" order by "ID" asc fetch next 10 rows only`},
		{"limit and offset", db.Table("users").On(conn).OrderBy("id").Limit(10).Offset(20),
			`select * from "USERS" order by "ID" asc offset 20 rows fetch next 10 rows only`},
		{"table alias", db.Table("users as u").On(conn).WhereEq("u.id", 1),
			`select * from "USERS" "U" where "U"."ID" = :1`},
		{"case-insensitive like", db.Table("users").On(conn).WhereLike("name", "ta%", false),
			`select * from "USERS" where lower("NAME") like lower(:1)`},
		{"case-sensitive like", db.Table("users").On(conn).WhereLike("name", "Ta%", true),
			`select * from "USERS" where "NAME" like :1`},
		{"random order", db.Table("users").On(conn).InRandomOrder(),
			`select * from "USERS" order by dbms_random.value`},
		{"null-safe equal", db.Table("users").On(conn).WhereNotDistinctFrom("team_id", nil),
			`select * from "USERS" where decode("TEAM_ID", :1, 1, 0) = 1`},
		{"lock for update", db.Table("users").On(conn).WhereEq("id", 1).LockForUpdate(),
			`select * from "USERS" where "ID" = :1 for update`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			sql, _, err := test.q.ToSQL(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if sql != test.want {
				t.Errorf("ToSQL =\n  %s\nwant\n  %s", sql, test.want)
			}
		})
	}
}

func TestUnsupportedFeaturesSayWhy(t *testing.T) {
	conn := offline(t)
	ctx := context.Background()

	checks := map[string]error{
		"insert":       db.Table("users").On(conn).Insert(ctx, db.Values{"name": "Taylor"}),
		"schema":       conn.Schema().Create(ctx, "users", func(table *db.Blueprint) { table.ID() }),
		"shared lock":  toSQLError(db.Table("users").On(conn).SharedLock()),
		"json path":    toSQLError(db.Table("users").On(conn).WhereEq("options->theme", "dark")),
		"date part":    toSQLError(db.Table("users").On(conn).WhereDate("created_at", "=", "2026-12-09")),
		"json length":  toSQLError(db.Table("users").On(conn).WhereJSONLength("options->langs", ">", 1)),
		"json has key": toSQLError(db.Table("users").On(conn).WhereJSONContainsKey("options->theme")),
	}
	_, err := db.Table("users").On(conn).WhereEq("id", 1).Delete(ctx)
	checks["delete"] = err
	_, err = conn.Schema().HasTable(ctx, "users")
	checks["has table"] = err

	for name, err := range checks {
		if !errors.Is(err, db.ErrOracleUnsupported) {
			t.Errorf("%s returned %v, want db.ErrOracleUnsupported", name, err)
		}
	}
}

func toSQLError(q *db.Query) error {
	_, _, err := q.ToSQL(context.Background())
	return err
}

func TestLowerColumnsKeepsQuotedNames(t *testing.T) {
	got := oracle.LowerColumns([]string{"ID", "CREATED_AT", "createdAt", "AGGREGATE", "Name"})
	want := []string{"id", "created_at", "createdAt", "aggregate", "Name"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("LowerColumns()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestFailureClassifiesOracleErrors(t *testing.T) {
	tests := []struct {
		code int
		want db.Failure
	}{
		{1, db.UniqueViolation},
		{2291, db.ForeignKeyViolation},
		{2292, db.ForeignKeyViolation},
		{60, db.Deadlock},
		{54, db.LockTimeout},
		{1722, db.InvalidValue},
		{2290, db.CheckViolation},
		{12514, db.MissingDatabase},
		{1017, db.ConnectionFailure},
		{12541, db.ConnectionFailure},
		{3113, db.LostConnection},
		{942, db.OtherFailure},
	}
	for _, test := range tests {
		err := network.NewOracleError(test.code)
		if got := oracle.Driver.Failure(err); got != test.want {
			t.Errorf("Failure(ORA-%05d) = %v, want %v", test.code, got, test.want)
		}
	}
	if got := oracle.Driver.Code(network.NewOracleError(1)); got != "ORA-00001" {
		t.Errorf("Code = %q, want ORA-00001", got)
	}
	if got := oracle.Driver.Code(errors.New("other")); got != "" {
		t.Errorf("Code of a non-Oracle error = %q, want empty", got)
	}
}

func TestARefusedDialIsAConnectionFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	_ = listener.Close() // nothing listens there now

	conn, err := db.Open(db.Config{URL: "oracle://app:secret@" + addr + "/FREEPDB1?connect%20timeout=2"}, oracle.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, err = conn.Exec(t.Context(), "select 1 from dual")
	if err == nil || db.FailureOf(err) != db.ConnectionFailure {
		t.Fatalf("Exec returned %v (failure %v), want a connection failure", err, db.FailureOf(err))
	}
}

// server opens LARAVEL_TEST_ORACLE_URL, such as
// oracle://laravel:password@127.0.0.1:1521/FREEPDB1, or skips the test.
func server(t *testing.T) *db.DB {
	t.Helper()
	url := os.Getenv("LARAVEL_TEST_ORACLE_URL")
	if url == "" {
		t.Skip("LARAVEL_TEST_ORACLE_URL isn't set")
	}
	conn, err := db.Open(db.Config{URL: url}, oracle.Driver)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return conn
}

func TestServerConnectsAndSelects(t *testing.T) {
	conn := server(t)
	ctx := t.Context()

	total, err := conn.SelectOne[int64](ctx, "select 2 + 3 from dual")
	if err != nil {
		t.Fatal(err)
	}
	if total != 5 {
		t.Errorf("select 2 + 3 = %d, want 5", total)
	}

	zone, err := conn.SelectOne[string](ctx, "select sessiontimezone from dual")
	if err != nil {
		t.Fatal(err)
	}
	if zone != "UTC" && zone != "+00:00" {
		t.Errorf("sessiontimezone = %q, want UTC", zone)
	}

	echoed, err := conn.SelectOne[string](ctx, "select ? from dual", "taylor")
	if err != nil {
		t.Fatal(err)
	}
	if echoed != "taylor" {
		t.Errorf("a bound ? read back %q, want taylor", echoed)
	}
}

type user struct {
	ID        int64     `db:"id"`
	Name      string    `db:"name"`
	CreatedAt time.Time `db:"created_at"`
}

func TestServerQueryBuilderReadsRows(t *testing.T) {
	conn := server(t)
	ctx := t.Context()
	table := "laravel_oracle_users"
	_, _ = conn.Exec(ctx, "drop table "+table)
	if _, err := conn.Exec(ctx, "create table "+table+" (id number(19) primary key, name varchar2(100) not null, created_at timestamp not null)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(context.Background(), "drop table "+table) })

	created := time.Date(2026, 12, 9, 13, 55, 0, 0, time.UTC)
	for i, name := range []string{"Taylor", "Abigail", "James"} {
		if _, err := conn.Exec(ctx, "insert into "+table+" (id, name, created_at) values (?, ?, ?)", i+1, name, created); err != nil {
			t.Fatal(err)
		}
	}

	users, err := db.Table(table).On(conn).Where("id", ">", 1).OrderBy("name").Get[user](ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].Name != "Abigail" || users[1].Name != "James" {
		t.Fatalf("Get returned %+v, want Abigail and James", users)
	}
	if !users[0].CreatedAt.Equal(created) {
		t.Errorf("created_at read back %v, want %v", users[0].CreatedAt, created)
	}

	first, err := db.Table(table+" as u").On(conn).WhereLike("u.name", "tay%", false).First[user](ctx)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != 1 {
		t.Errorf("First returned %+v, want Taylor", first)
	}

	page, err := db.Table(table).On(conn).OrderBy("id").Offset(1).Limit(1).Pluck[string](ctx, "name")
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 1 || page[0] != "Abigail" {
		t.Errorf("the second page holds %v, want [Abigail]", page)
	}

	count, err := db.Table(table).On(conn).Count(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 3 {
		t.Errorf("Count = %d, want 3", count)
	}

	exists, err := db.Table(table).On(conn).WhereEq("name", "Nobody").Exists(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("Exists found a row named Nobody")
	}

	_, err = conn.Exec(ctx, "insert into "+table+" (id, name, created_at) values (?, ?, ?)", 1, "Again", created)
	if db.FailureOf(err) != db.UniqueViolation {
		t.Errorf("a duplicate id returned %v (failure %v), want a unique violation", err, db.FailureOf(err))
	}
}
