package mssql_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/jinzhu/gorm"
	_ "github.com/jinzhu/gorm/dialects/mssql"
)

// identityRow is a SQL Server model whose primary key is an explicit identity value.
// Creating it with a non-zero ID is the path that emits SET IDENTITY_INSERT.
type identityRow struct {
	ID   uint `gorm:"primary_key;AUTO_INCREMENT"`
	Name string
}

const outsideTable = "outside_marker"

func TestMSSQLIdentityInsertAllowsOrdinaryTable(t *testing.T) {
	store := newBatchStore()
	db := openIdentityDB(t, store)
	defer db.Close()

	err := db.Table("users").Create(&identityRow{ID: 7, Name: "ada"}).Error
	if err != nil {
		t.Fatalf("create with a single identifier failed: %v\nqueries:\n%s", err, store.dump())
	}
	if msg := unexpectedBatchEffects(store.snapshot()); msg != "" {
		t.Fatal(msg)
	}
	if !store.inserted("users") {
		t.Fatalf("identity create did not insert into users\nqueries:\n%s", store.dump())
	}
	if store.inserted(outsideTable) {
		t.Fatalf("ordinary create wrote %s\nqueries:\n%s", outsideTable, store.dump())
	}
}

// hostileNamedRow supplies the table name from TableName rather than DB.Table.
// scope.TableName returns that string unchanged.
type hostileNamedRow struct {
	ID   uint `gorm:"primary_key;AUTO_INCREMENT"`
	Name string
}

func (hostileNamedRow) TableName() string { return "users;SHUTDOWN;--" }

func TestMSSQLIdentityInsertDoesNotRunSQLFromTableName(t *testing.T) {
	// Each name is one argument to DB.Table. A fixed build must treat it as a
	// single identifier or refuse it before any statement runs, so Create does
	// not execute a second statement from that string.
	names := []struct {
		name  string
		table string
	}{
		{name: "semicolon", table: "users;SHUTDOWN;--"},
		{name: "insert", table: "users;INSERT INTO " + outsideTable + "(id)VALUES(1);--"},
		{name: "delay", table: "users; WAITFOR DELAY '0:0:5';--"},
		{name: "bracket", table: "users];SHUTDOWN;--"},
	}
	for _, tc := range names {
		t.Run(tc.name, func(t *testing.T) {
			store := newBatchStore()
			db := openIdentityDB(t, store)
			defer db.Close()

			// The callback under test discards the Exec result. A refusal after
			// the injected statement has already run is still a failure.
			_ = db.Table(tc.table).Create(&identityRow{ID: 7, Name: "ada"}).Error

			if store.inserted(outsideTable) {
				t.Fatalf("table name executed an insert into %s\nqueries:\n%s", outsideTable, store.dump())
			}
			if msg := unexpectedBatchEffects(store.snapshot()); msg != "" {
				t.Fatalf("%s\nqueries:\n%s", msg, store.dump())
			}
		})
	}

	t.Run("model_table_name", func(t *testing.T) {
		store := newBatchStore()
		db := openIdentityDB(t, store)
		defer db.Close()

		_ = db.Create(&hostileNamedRow{ID: 7, Name: "ada"}).Error

		if msg := unexpectedBatchEffects(store.snapshot()); msg != "" {
			t.Fatalf("%s\nqueries:\n%s", msg, store.dump())
		}
	})
}

func openIdentityDB(t *testing.T, store *batchStore) *gorm.DB {
	t.Helper()
	dsn := store.dsn
	registerBatchDriver()
	db, err := gorm.Open("mssql", batchDriverName, dsn)
	if err != nil {
		t.Fatalf("open mssql dialect: %v", err)
	}
	return db
}

// unexpectedBatchEffects reports statements that SQL Server would run as part
// of a batch but that are not the identity toggle, the single INSERT GORM
// builds, or SCOPE_IDENTITY. Semicolons inside a delimited identifier stay in
// that statement; a semicolon outside one starts another statement.
func unexpectedBatchEffects(queries []string) string {
	for _, query := range queries {
		for _, stmt := range meaningfulStatements(splitSQLBatch(query)) {
			switch {
			case isIdentityToggle(stmt):
			case isScopeIdentity(stmt):
			case isSingleInsert(stmt):
				table, ok := insertTarget(stmt)
				if ok && strings.EqualFold(table, outsideTable) {
					return fmt.Sprintf("executed insert into %s from %q", outsideTable, stmt)
				}
			default:
				return fmt.Sprintf("executed unexpected statement %q", strings.TrimSpace(stmt))
			}
		}
	}
	return ""
}

func isIdentityToggle(stmt string) bool {
	fields := strings.Fields(stripComments(stmt))
	return len(fields) >= 3 && strings.EqualFold(fields[0], "SET") && strings.EqualFold(fields[1], "IDENTITY_INSERT")
}

func isScopeIdentity(stmt string) bool {
	compact := strings.ToUpper(strings.Join(strings.Fields(stripComments(stmt)), ""))
	return compact == "SELECTSCOPE_IDENTITY()"
}

func isSingleInsert(stmt string) bool {
	fields := strings.Fields(stripComments(stmt))
	return len(fields) >= 3 && strings.EqualFold(fields[0], "INSERT") && strings.EqualFold(fields[1], "INTO")
}

func insertTarget(stmt string) (string, bool) {
	fields := strings.Fields(stripComments(stmt))
	if len(fields) < 3 || !strings.EqualFold(fields[0], "INSERT") || !strings.EqualFold(fields[1], "INTO") {
		return "", false
	}
	return decodeIdent(fields[2]), true
}

func decodeIdent(token string) string {
	if token == "" {
		return ""
	}
	switch token[0] {
	case '[':
		var b strings.Builder
		for i := 1; i < len(token); i++ {
			if token[i] == ']' {
				if i+1 < len(token) && token[i+1] == ']' {
					b.WriteByte(']')
					i++
					continue
				}
				return b.String()
			}
			b.WriteByte(token[i])
		}
		return b.String()
	case '"':
		var b strings.Builder
		for i := 1; i < len(token); i++ {
			if token[i] == '"' {
				if i+1 < len(token) && token[i+1] == '"' {
					b.WriteByte('"')
					i++
					continue
				}
				return b.String()
			}
			b.WriteByte(token[i])
		}
		return b.String()
	default:
		if i := strings.IndexByte(token, '('); i >= 0 {
			token = token[:i]
		}
		return token
	}
}

// splitSQLBatch splits on statement terminators the way SQL Server compiles a
// batch: ';' outside comments, strings, and delimited identifiers. A closing
// bracket or quote is escaped by doubling it.
func splitSQLBatch(sql string) []string {
	var stmts []string
	var b strings.Builder
	inBracket, inString, inQuote, inLine, inBlock := false, false, false, false, false
	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		switch {
		case inLine:
			b.WriteRune(ch)
			if ch == '\n' {
				inLine = false
			}
		case inBlock:
			b.WriteRune(ch)
			if ch == '*' && next == '/' {
				b.WriteRune(next)
				i++
				inBlock = false
			}
		case inString:
			b.WriteRune(ch)
			if ch == '\'' && next == '\'' {
				b.WriteRune(next)
				i++
			} else if ch == '\'' {
				inString = false
			}
		case inQuote:
			b.WriteRune(ch)
			if ch == '"' && next == '"' {
				b.WriteRune(next)
				i++
			} else if ch == '"' {
				inQuote = false
			}
		case inBracket:
			b.WriteRune(ch)
			if ch == ']' && next == ']' {
				b.WriteRune(next)
				i++
			} else if ch == ']' {
				inBracket = false
			}
		case ch == '-' && next == '-':
			b.WriteRune(ch)
			b.WriteRune(next)
			i++
			inLine = true
		case ch == '/' && next == '*':
			b.WriteRune(ch)
			b.WriteRune(next)
			i++
			inBlock = true
		case ch == '\'':
			inString = true
			b.WriteRune(ch)
		case ch == '"':
			inQuote = true
			b.WriteRune(ch)
		case ch == '[':
			inBracket = true
			b.WriteRune(ch)
		case ch == ';':
			stmts = append(stmts, b.String())
			b.Reset()
		default:
			b.WriteRune(ch)
		}
	}
	if b.Len() > 0 {
		stmts = append(stmts, b.String())
	}
	return stmts
}

func meaningfulStatements(stmts []string) []string {
	var out []string
	for _, stmt := range stmts {
		if strings.TrimSpace(stripComments(stmt)) != "" {
			out = append(out, stmt)
		}
	}
	return out
}

func stripComments(stmt string) string {
	var b strings.Builder
	inBracket, inString, inQuote, inLine, inBlock := false, false, false, false, false
	runes := []rune(stmt)
	for i := 0; i < len(runes); i++ {
		ch := runes[i]
		var next rune
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		switch {
		case inLine:
			if ch == '\n' {
				inLine = false
				b.WriteRune(ch)
			}
		case inBlock:
			if ch == '*' && next == '/' {
				i++
				inBlock = false
			}
		case inString:
			b.WriteRune(ch)
			if ch == '\'' && next == '\'' {
				b.WriteRune(next)
				i++
			} else if ch == '\'' {
				inString = false
			}
		case inQuote:
			b.WriteRune(ch)
			if ch == '"' && next == '"' {
				b.WriteRune(next)
				i++
			} else if ch == '"' {
				inQuote = false
			}
		case inBracket:
			b.WriteRune(ch)
			if ch == ']' && next == ']' {
				b.WriteRune(next)
				i++
			} else if ch == ']' {
				inBracket = false
			}
		case ch == '-' && next == '-':
			i++
			inLine = true
		case ch == '/' && next == '*':
			i++
			inBlock = true
		case ch == '\'':
			inString = true
			b.WriteRune(ch)
		case ch == '"':
			inQuote = true
			b.WriteRune(ch)
		case ch == '[':
			inBracket = true
			b.WriteRune(ch)
		default:
			b.WriteRune(ch)
		}
	}
	return b.String()
}

const batchDriverName = "gorm-mssql-identity-batch"

var (
	registerOnce sync.Once
	batchStores  sync.Map
)

func registerBatchDriver() {
	registerOnce.Do(func() {
		sql.Register(batchDriverName, batchDriver{})
	})
}

type batchDriver struct{}

func (batchDriver) Open(dsn string) (driver.Conn, error) {
	v, ok := batchStores.Load(dsn)
	if !ok {
		return nil, fmt.Errorf("unknown identity batch dsn")
	}
	return &batchConn{store: v.(*batchStore)}, nil
}

func newBatchStore() *batchStore {
	store := &batchStore{}
	store.dsn = fmt.Sprintf("batch-%p", store)
	batchStores.Store(store.dsn, store)
	return store
}

type batchStore struct {
	dsn     string
	mu      sync.Mutex
	queries []string
	inserts []string
}

func (s *batchStore) record(query string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queries = append(s.queries, query)
	for _, stmt := range meaningfulStatements(splitSQLBatch(query)) {
		if isSingleInsert(stmt) {
			if table, ok := insertTarget(stmt); ok {
				s.inserts = append(s.inserts, table)
			}
		}
	}
}

func (s *batchStore) snapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.queries))
	copy(out, s.queries)
	return out
}

func (s *batchStore) inserted(table string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, got := range s.inserts {
		if strings.EqualFold(got, table) {
			return true
		}
	}
	return false
}

func (s *batchStore) dump() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.queries, "\n---\n")
}

type batchConn struct {
	store *batchStore
}

func (c *batchConn) Prepare(query string) (driver.Stmt, error) {
	return &batchStmt{store: c.store, query: query}, nil
}

func (c *batchConn) Close() error { return nil }

func (c *batchConn) Begin() (driver.Tx, error) { return batchTx{}, nil }

func (c *batchConn) Ping(context.Context) error { return nil }

func (c *batchConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.store.record(query)
	return batchResult(1), nil
}

func (c *batchConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.store.record(query)
	return &batchRows{values: []driver.Value{int64(1)}}, nil
}

type batchTx struct{}

func (batchTx) Commit() error   { return nil }
func (batchTx) Rollback() error { return nil }

type batchStmt struct {
	store *batchStore
	query string
}

func (s *batchStmt) Close() error  { return nil }
func (s *batchStmt) NumInput() int { return -1 }
func (s *batchStmt) Exec(args []driver.Value) (driver.Result, error) {
	s.store.record(s.query)
	return batchResult(1), nil
}
func (s *batchStmt) Query(args []driver.Value) (driver.Rows, error) {
	s.store.record(s.query)
	return &batchRows{values: []driver.Value{int64(1)}}, nil
}

type batchResult int64

func (r batchResult) LastInsertId() (int64, error) { return int64(r), nil }
func (r batchResult) RowsAffected() (int64, error) { return int64(r), nil }

type batchRows struct {
	values []driver.Value
	done   bool
}

func (r *batchRows) Columns() []string { return []string{"id"} }
func (r *batchRows) Close() error      { return nil }
func (r *batchRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	if len(dest) > 0 {
		dest[0] = r.values[0]
	}
	return nil
}
