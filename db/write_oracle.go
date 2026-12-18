package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The writes in this file are Oracle's versions of the query builder's
// inserts, updates, and deletes, kept apart from write.go so the fork stays
// close to upstream.

const (
	// oracleSource names an upsert's incoming rows, which Oracle merges
	// from a select.
	oracleSource = "laravel_source"
	// oracleInLimit is the most values that Oracle takes in one in list,
	// above which it returns ORA-01795.
	oracleInLimit = 1000
	// oracleRowidSize is the room an out bind leaves for a rowid. A heap
	// table's rowid has 18 characters, and an index-organized table's
	// logical rowid more.
	oracleRowidSize = 4000
)

// oracleInsertGetID runs an insert that returns the new row's id column into
// an out bind, as Oracle has no last insert id.
func oracleInsertGetID(ctx context.Context, conn *DB, statement string, args []any) (int64, error) {
	var id int64
	args = append(args, sql.Out{Dest: &id})
	if _, err := conn.ExecContext(ctx, conn.rebind(statement+" returning "+conn.quote("id")+" into ?"), args...); err != nil {
		return 0, err
	}

	return id, nil
}

// oracleInsertOrIgnore inserts each row in one PL/SQL block that skips a row
// violating a unique constraint, and counts the rows it inserted. The block
// runs as one statement, so another error undoes every row in it.
func (q *Query) oracleInsertOrIgnore(ctx context.Context, conn *DB, rows []Values) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	// The rows need the same columns, as in one insert.
	if _, _, err := q.insertSQL(conn, "insert into", rows); err != nil {
		return 0, err
	}

	var sb strings.Builder
	var args []any
	sb.WriteString("declare laravel_inserted number := 0; begin ")
	for _, row := range rows {
		statement, more, err := q.insertSQL(conn, "insert into", []Values{row})
		if err != nil {
			return 0, err
		}
		sb.WriteString("begin ")
		sb.WriteString(statement)
		sb.WriteString("; laravel_inserted := laravel_inserted + 1; exception when dup_val_on_index then null; end; ")
		args = append(args, more...)
	}
	sb.WriteString("? := laravel_inserted; end;")

	var inserted int64
	args = append(args, sql.Out{Dest: &inserted})
	if _, err := conn.ExecContext(ctx, conn.rebind(sb.String()), args...); err != nil {
		return 0, err
	}

	return inserted, nil
}

// oracleUpsert merges rows into the table, matching existing rows on unique:
//
//	merge into "T" using (select ? "A", ? "B" from dual union all ...) "LARAVEL_SOURCE"
//	on ("T"."A" = "LARAVEL_SOURCE"."A")
//	when matched then update set "B" = "LARAVEL_SOURCE"."B"
//	when not matched then insert ("A", "B") values ("LARAVEL_SOURCE"."A", "LARAVEL_SOURCE"."B")
//
// Oracle can't update a column that the merge matches on (ORA-38104), so a
// set that writes a unique column's incoming value, which changes nothing,
// is left out.
func (q *Query) oracleUpsert(ctx context.Context, conn *DB, rows []Values, unique []string, update []upsertSet) (int64, error) {
	if err := q.writable(conn); err != nil {
		return 0, err
	}
	if len(unique) == 0 {
		return 0, errors.New("db: an upsert on Oracle needs the unique columns that it merges on")
	}
	rows = resolveRows(rows)
	columns := slices.Sorted(maps.Keys(rows[0]))
	if len(columns) == 0 {
		return 0, errors.New("db: an insert needs at least one column")
	}

	if err := duplicateKeys(ctx, conn, rows, unique); err != nil {
		return 0, err
	}

	d := conn.dialect
	target := q.tableName()
	if _, alias, ok := cutAlias(q.table); ok {
		target = alias
	}

	var sb strings.Builder
	sb.WriteString("merge into ")
	d.writeQuoted(&sb, q.into(d))
	sb.WriteString(" using (")
	args, err := writeOracleRows(&sb, nil, conn, rows, columns, true)
	if err != nil {
		return 0, err
	}
	sb.WriteString(") ")
	d.writeQuoted(&sb, oracleSource)
	sb.WriteString(" on (")
	for i, column := range unique {
		if i > 0 {
			sb.WriteString(" and ")
		}
		d.writeQuoted(&sb, target+"."+column)
		sb.WriteString(" = ")
		d.writeQuoted(&sb, oracleSource+"."+column)
	}
	sb.WriteByte(')')

	first := true
	for _, set := range update {
		if slices.Contains(unique, set.column) && isExcluded(set.value, set.column) {
			continue
		}
		value, err := conn.operand(set.value)
		if err != nil {
			return 0, err
		}
		value, err = conn.resolveExcluded(value)
		if err != nil {
			return 0, err
		}
		if first {
			sb.WriteString(" when matched then update set ")
			first = false
		} else {
			sb.WriteString(", ")
		}
		d.writeQuoted(&sb, set.column)
		sb.WriteString(" = ")
		sb.WriteString(value.SQL)
		args = append(args, value.Args...)
	}

	sb.WriteString(" when not matched then insert (")
	for i, column := range columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		d.writeQuoted(&sb, column)
	}
	sb.WriteString(") values (")
	for i, column := range columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		d.writeQuoted(&sb, oracleSource+"."+column)
	}
	sb.WriteByte(')')

	return affected(ctx, conn, sb.String(), args)
}

// duplicateKeys returns an error naming two rows with the same values in
// the unique columns. Oracle refuses to merge one key twice, with ORA-30926
// when the table has the key and ORA-00001 when it doesn't, so the upsert
// fails the same way either time, before it runs. A key holding raw SQL
// can't be compared, and isn't.
func duplicateKeys(ctx context.Context, conn *DB, rows []Values, unique []string) error {
	seen := make(map[string]int, len(rows))
	key := make([]any, len(unique))
	for i, row := range rows {
		raw := false
		for j, column := range unique {
			key[j] = row[column]
			if _, ok := key[j].(Expr); ok {
				raw = true
			}
		}
		if raw {
			continue
		}
		bound, err := conn.bound(ctx, key)
		if err != nil {
			return err
		}
		var sb strings.Builder
		for _, value := range bound {
			if t, ok := value.(time.Time); ok {
				value = t.UTC()
			}
			fmt.Fprintf(&sb, "%T=%v\x00", value, value)
		}
		if first, ok := seen[sb.String()]; ok {
			return fmt.Errorf("db: rows %d and %d of the upsert have the same %s, and Oracle merges each key once: leave one of them out", first, i, strings.Join(unique, ", "))
		}
		seen[sb.String()] = i
	}

	return nil
}

// isExcluded reports whether value is [Excluded] of column.
func isExcluded(value any, column string) bool {
	expr, ok := value.(Expr)
	if !ok || expr.SQL != "?" || len(expr.Args) != 1 {
		return false
	}
	e, ok := expr.Args[0].(excluded)

	return ok && string(e) == column
}

// writeOracleRows writes rows as a select of each from dual, joined by union
// all. When aliased, the first select names its values after the columns.
func writeOracleRows(sb *strings.Builder, args []any, conn *DB, rows []Values, columns []string, aliased bool) ([]any, error) {
	d := conn.dialect
	for i, row := range rows {
		if len(row) != len(columns) {
			return nil, fmt.Errorf("db: every inserted row needs the same columns, but row %d has %d and row 0 has %d", i, len(row), len(columns))
		}
		if i > 0 {
			sb.WriteString(" union all ")
		}
		sb.WriteString("select ")
		for j, column := range columns {
			value, ok := row[column]
			if !ok {
				return nil, fmt.Errorf("db: every inserted row needs the same columns, but row %d has no %s", i, column)
			}
			if j > 0 {
				sb.WriteString(", ")
			}
			var err error
			if args, err = writeOperand(sb, args, conn, value); err != nil {
				return nil, err
			}
			if aliased && i == 0 {
				sb.WriteByte(' ')
				d.writeQuoted(sb, unqualified(column))
			}
		}
		sb.WriteString(" from dual")
	}

	return args, nil
}

// oracleTruncate truncates the table and starts its identity columns at 1
// again, as truncate leaves them where they were. Truncate is DDL, so it
// commits the transaction that it runs in.
func oracleTruncate(ctx context.Context, conn *DB, table string) error {
	if _, err := conn.ExecContext(ctx, "truncate table "+conn.quote(table)); err != nil {
		return err
	}

	type identity struct {
		Column     string `db:"column_name"`
		Generation string `db:"generation_type"`
		OnNull     string `db:"default_on_null"`
	}
	query := "select i.column_name, i.generation_type, c.default_on_null from user_tab_identity_cols i" +
		" join user_tab_columns c on c.table_name = i.table_name and c.column_name = i.column_name" +
		" where i.table_name = ?"
	args := []any{strings.ToUpper(table)}
	if owner, name, ok := strings.Cut(table, "."); ok {
		query = "select i.column_name, i.generation_type, c.default_on_null from all_tab_identity_cols i" +
			" join all_tab_columns c on c.owner = i.owner and c.table_name = i.table_name and c.column_name = i.column_name" +
			" where i.owner = ? and i.table_name = ?"
		args = []any{strings.ToUpper(owner), strings.ToUpper(name)}
	}
	columns, err := conn.Select[identity](ctx, query, args...)
	if err != nil {
		return err
	}
	for _, column := range columns {
		generation := "always"
		switch {
		case column.Generation == "BY DEFAULT" && column.OnNull == "YES":
			generation = "by default on null"
		case column.Generation == "BY DEFAULT":
			generation = "by default"
		}
		// Oracle folds unquoted names to uppercase, and the dictionary
		// holds each name as Oracle stores it.
		name := `"` + strings.ReplaceAll(column.Column, `"`, `""`) + `"`
		statement := "alter table " + conn.quote(table) + " modify (" + name + " generated " + generation + " as identity (start with 1))"
		if _, err := conn.ExecContext(ctx, statement); err != nil {
			return err
		}
	}

	return nil
}

// oracleInsertReturning inserts each row with returning rowid into an out
// bind, in a transaction, then reads the inserted rows by rowid. Oracle 19c
// returns into binds one row at a time and has no returning *.
func (q *Query) oracleInsertReturning(ctx context.Context, conn *DB, rows []Values, dst any) error {
	// The rows need the same columns, as in one insert.
	if _, _, err := q.insertSQL(conn, "insert into", rows); err != nil {
		return err
	}

	return conn.transaction(ctx, func(tx *DB) error {
		rowids := make([]string, 0, len(rows))
		for _, row := range rows {
			statement, args, err := q.insertSQL(tx, "insert into", []Values{row})
			if err != nil {
				return err
			}
			rowid := strings.Repeat(" ", oracleRowidSize)
			args = append(args, sql.Out{Dest: &rowid})
			if _, err := tx.ExecContext(ctx, tx.rebind(statement+" returning rowid into ?"), args...); err != nil {
				return err
			}
			rowids = append(rowids, strings.TrimSpace(rowid))
		}

		return q.oracleRead(ctx, tx, rowids, dst)
	})
}

// oracleUpdateReturning locks the matching rows, updates them by rowid, and
// reads them back, in a transaction.
func (q *Query) oracleUpdateReturning(ctx context.Context, conn *DB, values Values, dst any) error {
	if _, _, err := q.updateSQL(conn, values); err != nil {
		return err
	}

	return conn.transaction(ctx, func(tx *DB) error {
		rowids, err := q.oracleLock(ctx, tx)
		if err != nil {
			return err
		}
		if len(rowids) > 0 {
			statement, args, err := q.byRowid(rowids).updateSQL(tx, values)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, tx.rebind(statement), args...); err != nil {
				return err
			}
		}

		return q.oracleRead(ctx, tx, rowids, dst)
	})
}

// oracleDeleteReturning locks the matching rows, reads them, and deletes
// them by rowid, in a transaction.
func (q *Query) oracleDeleteReturning(ctx context.Context, conn *DB, dst any) error {
	if _, _, err := q.writeSQL(conn, "delete from "+conn.quote(q.table), nil); err != nil {
		return err
	}

	return conn.transaction(ctx, func(tx *DB) error {
		rowids, err := q.oracleLock(ctx, tx)
		if err != nil {
			return err
		}
		if err := q.oracleRead(ctx, tx, rowids, dst); err != nil {
			return err
		}
		if len(rowids) == 0 {
			return nil
		}
		statement, args, err := q.byRowid(rowids).writeSQL(tx, "delete from "+tx.quote(q.table), nil)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, tx.rebind(statement), args...)

		return err
	})
}

// oracleLock selects the rowids of the matching rows for update.
func (q *Query) oracleLock(ctx context.Context, conn *DB) ([]string, error) {
	c := q.clone()
	c.columns, c.orders, c.keys = []selected{unnamed(fixed("rowidtochar(rowid)"))}, nil, nil
	c.lock = "update"
	statement, args, err := c.compileSelect(conn)
	if err != nil {
		return nil, err
	}
	rows, err := conn.rows(ctx, statementHold, conn.rebind(statement), args...)
	if err != nil {
		return nil, err
	}
	var rowids []string
	err = scanAll(rows, &rowids, q.source(conn))

	return rowids, err
}

// byRowid returns the query matching only the rows with rowids.
func (q *Query) byRowid(rowids []string) *Query {
	values := make([]any, len(rowids))
	for i, rowid := range rowids {
		values[i] = rowid
	}
	c := q.clone()
	c.wheres = []condition{{boolean: "and", sql: func(conn *DB) (Expr, error) {
		var sb strings.Builder
		args, err := writeOracleIn(&sb, nil, conn, "rowid", "in", values, func(v any) any { return v })
		return Expr{SQL: sb.String(), Args: args}, err
	}}}

	return c
}

// oracleRead reads the rows with rowids, in their order, as the query
// selects them, and scans them into dst as [Query.returning] does.
func (q *Query) oracleRead(ctx context.Context, conn *DB, rowids []string, dst any) error {
	d := conn.dialect
	table := q.tableName()
	if _, alias, ok := cutAlias(q.table); ok {
		table = alias
	}

	var sb strings.Builder
	var args []any
	sb.WriteString("select ")
	if len(q.columns) == 0 {
		d.writeQuoted(&sb, table+".*")
	}
	for i, col := range q.columns {
		if i > 0 {
			sb.WriteString(", ")
		}
		if col.sql == nil {
			sql, err := d.selected(col.name)
			if err != nil {
				return err
			}
			sb.WriteString(sql)
			continue
		}
		expr, err := col.sql(conn)
		if err != nil {
			return err
		}
		sb.WriteString(expr.SQL)
		args = append(args, expr.Args...)
	}
	sb.WriteString(" from ")
	d.writeQuoted(&sb, q.table)
	if len(rowids) == 0 {
		sb.WriteString(" where 0 = 1")
	} else {
		sb.WriteString(" join (")
		for i, rowid := range rowids {
			if i > 0 {
				sb.WriteString(" union all ")
			}
			sb.WriteString("select ? ")
			if i == 0 {
				sb.WriteString(`"LARAVEL_ROWID", `)
			} else {
				sb.WriteString(", ")
			}
			sb.WriteString(strconv.Itoa(i))
			if i == 0 {
				sb.WriteString(` "LARAVEL_ORDER"`)
			}
			sb.WriteString(" from dual")
			args = append(args, rowid)
		}
		sb.WriteString(`) "LARAVEL_RETURNING" on `)
		d.writeQuoted(&sb, table)
		sb.WriteString(`.rowid = chartorowid("LARAVEL_RETURNING"."LARAVEL_ROWID") order by "LARAVEL_RETURNING"."LARAVEL_ORDER"`)
	}

	rows, err := conn.rows(ctx, statementHold, conn.rebind(sb.String()), args...)
	if err != nil {
		return err
	}
	if target := reflect.TypeOf(dst); target.Kind() == reflect.Pointer && target.Elem().Kind() == reflect.Slice && target.Elem() != bytesType {
		return scanAll(rows, dst, q.source(conn))
	}

	return scanOne(rows, dst, q.source(conn))
}

// writeOracleIn writes an in or not in condition on left with more values
// than Oracle takes in one list, as lists of at most [oracleInLimit] joined
// by or, or by and for not in.
func writeOracleIn(sb *strings.Builder, args []any, conn *DB, left, op string, values []any, bind func(any) any) ([]any, error) {
	joiner := " or "
	if op == "not in" {
		joiner = " and "
	}
	sb.WriteByte('(')
	for start := 0; start < len(values); start += oracleInLimit {
		if start > 0 {
			sb.WriteString(joiner)
		}
		sb.WriteString(left)
		sb.WriteByte(' ')
		sb.WriteString(op)
		sb.WriteString(" (")
		for j, arg := range values[start:min(start+oracleInLimit, len(values))] {
			if j > 0 {
				sb.WriteString(", ")
			}
			var err error
			if args, err = writeOperand(sb, args, conn, bind(arg)); err != nil {
				return nil, err
			}
		}
		sb.WriteByte(')')
	}
	sb.WriteByte(')')

	return args, nil
}
