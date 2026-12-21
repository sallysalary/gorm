package gorm_test

import (
	"fmt"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jinzhu/gorm"
)

// schemaRow is an application table whose schema helpers must not treat
// caller-supplied names as SQL.
type schemaRow struct {
	ID   int `gorm:"primary_key"`
	Name string
}

func (schemaRow) TableName() string { return "schema_rows" }

type sqlCapture struct {
	statements []string
}

func (c *sqlCapture) Print(values ...interface{}) {
	if len(values) < 4 {
		return
	}
	kind, ok := values[0].(string)
	if !ok || kind != "sql" {
		return
	}
	statement, ok := values[3].(string)
	if ok {
		c.statements = append(c.statements, statement)
	}
}

func openSQLiteSchemaDB(t *testing.T) (*gorm.DB, *sqlCapture) {
	t.Helper()
	dir, err := ioutil.TempDir("", "gorm-schema-ident")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	db, err := gorm.Open("sqlite3", filepath.Join(dir, "app.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	db.DB().SetMaxOpenConns(1)
	capture := &sqlCapture{}
	db.SetLogger(capture)
	db.LogMode(true)
	prepareSchemaTable(t, db, &schemaRow{})
	capture.statements = nil
	return db, capture
}

func openPostgresSchemaDB(t *testing.T) (*gorm.DB, *sqlCapture) {
	t.Helper()
	dsn := os.Getenv("GORM_SCHEMA_POSTGRES_DSN")
	if dsn == "" {
		dsn = "host=/var/run/postgresql user=gormtest dbname=gormtest sslmode=disable"
	}
	db, err := gorm.Open("postgres", dsn)
	if err != nil {
		t.Skipf("postgres is not available for schema injection tests: %v", err)
	}
	if err := db.DB().Ping(); err != nil {
		db.Close()
		t.Skipf("postgres is not available for schema injection tests: %v", err)
	}
	t.Cleanup(func() {
		db.Exec(`DROP TABLE IF EXISTS pg_schema_rows CASCADE`)
		db.Close()
	})
	capture := &sqlCapture{}
	db.SetLogger(capture)
	db.LogMode(true)
	prepareSchemaTable(t, db, &pgSchemaRow{})
	capture.statements = nil
	return db, capture
}

type pgSchemaRow struct {
	ID   int `gorm:"primary_key"`
	Name string
}

func (pgSchemaRow) TableName() string { return "pg_schema_rows" }

func prepareSchemaTable(t *testing.T, db *gorm.DB, model interface{}) {
	t.Helper()
	if err := db.DropTableIfExists(model).Error; err != nil {
		t.Fatalf("drop: %v", err)
	}
	if err := db.AutoMigrate(model).Error; err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Create(modelValue(model)).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
}

func modelValue(model interface{}) interface{} {
	switch model.(type) {
	case *pgSchemaRow:
		return &pgSchemaRow{ID: 1, Name: "sentinel-value"}
	default:
		return &schemaRow{ID: 1, Name: "sentinel-value"}
	}
}

// columnPayloads are not plain identifiers. The first ends the surrounding
// column list. The second also ends a wrapping identifier quote, so a fix
// that quotes the delimiter without escaping it still runs the second statement.
func columnPayloads(table, marker string) []string {
	inject := fmt.Sprintf("CREATE TABLE %s AS SELECT name AS stolen FROM %s", marker, table)
	return []string{
		fmt.Sprintf("id); %s; --", inject),
		fmt.Sprintf("id\"); %s; --", inject),
	}
}

func runSchemaCall(t *testing.T, db *gorm.DB, capture *sqlCapture, marker string, call func() error) {
	t.Helper()
	capture.statements = nil
	var err error
	var recovered interface{}
	func() {
		defer func() { recovered = recover() }()
		err = call()
	}()

	stolen, found := stolenValue(db, marker)
	submitted := append([]string(nil), capture.statements...)
	// A driver that stops on the first error still received the attacker's
	// statement. Quoting without escaping leaves that statement outside the quotes.
	submittedRaw := false
	for _, statement := range submitted {
		if containsUnquoted(statement, "CREATE TABLE "+marker) {
			submittedRaw = true
			break
		}
	}
	if found || submittedRaw {
		if found {
			_, _ = db.DB().Exec("DROP TABLE IF EXISTS " + marker)
		}
		t.Errorf("schema call sent attacker SQL for %s (copied %q, found row: %v, error: %v, panic: %v) statements: %q", marker, stolen, found, err, recovered, submitted)
	}
}

// containsUnquoted reports whether needle appears outside single- or double-quoted SQL literals.
func containsUnquoted(sql, needle string) bool {
	inSingle, inDouble := false, false
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		switch {
		case inSingle:
			if c == '\'' {
				if i+1 < len(sql) && sql[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
		case inDouble:
			if c == '"' {
				if i+1 < len(sql) && sql[i+1] == '"' {
					i++
					continue
				}
				inDouble = false
			}
		case c == '\'':
			inSingle = true
		case c == '"':
			inDouble = true
		case strings.HasPrefix(sql[i:], needle):
			return true
		}
	}
	return false
}

func stolenValue(db *gorm.DB, marker string) (string, bool) {
	var stolen string
	err := db.DB().QueryRow(fmt.Sprintf("SELECT stolen FROM %s LIMIT 1", marker)).Scan(&stolen)
	if err != nil {
		return "", false
	}
	return stolen, true
}

func TestAddIndexDoesNotRunAttackerSQL(t *testing.T) {
	db, capture := openSQLiteSchemaDB(t)
	for i, column := range columnPayloads("schema_rows", "idx_marker") {
		column := column
		runSchemaCall(t, db, capture, "idx_marker", func() error {
			return db.Model(&schemaRow{}).AddIndex(fmt.Sprintf("idx_schema_%d", i), column).Error
		})
	}
}

func TestAddUniqueIndexDoesNotRunAttackerSQL(t *testing.T) {
	db, capture := openSQLiteSchemaDB(t)
	for i, column := range columnPayloads("schema_rows", "uniq_marker") {
		column := column
		runSchemaCall(t, db, capture, "uniq_marker", func() error {
			return db.Model(&schemaRow{}).AddUniqueIndex(fmt.Sprintf("uidx_schema_%d", i), column).Error
		})
	}
}

func TestAddIndexNameDoesNotRunAttackerSQL(t *testing.T) {
	db, capture := openSQLiteSchemaDB(t)
	table := "schema_rows"
	marker := "idx_name_marker"
	inject := fmt.Sprintf("CREATE TABLE %s AS SELECT name AS stolen FROM %s", marker, table)
	payloads := []string{
		fmt.Sprintf("idx_break ON %s(id); %s; --", table, inject),
		fmt.Sprintf("idx_break\" ON %s(id); %s; --", table, inject),
	}
	for _, indexName := range payloads {
		indexName := indexName
		runSchemaCall(t, db, capture, marker, func() error {
			return db.Model(&schemaRow{}).AddIndex(indexName, "id").Error
		})
	}
}

func TestAddForeignKeyFieldDoesNotRunAttackerSQL(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		assertForeignKeyField(t, mustSQLite(t), "schema_rows", &schemaRow{})
	})
	t.Run("postgres", func(t *testing.T) {
		db, capture := openPostgresSchemaDB(t)
		assertForeignKeyField(t, schemaHandle{db, capture}, "pg_schema_rows", &pgSchemaRow{})
	})
}

type schemaHandle struct {
	db      *gorm.DB
	capture *sqlCapture
}

func mustSQLite(t *testing.T) schemaHandle {
	t.Helper()
	db, capture := openSQLiteSchemaDB(t)
	return schemaHandle{db, capture}
}

func assertForeignKeyField(t *testing.T, h schemaHandle, table string, model interface{}) {
	t.Helper()
	marker := "fk_marker"
	// The field is interpolated inside FOREIGN KEY (...). Close that list with a
	// valid REFERENCES clause so the leading ALTER can succeed, then run a second
	// statement. The helper's own REFERENCES and ON DELETE / ON UPDATE clauses
	// follow the injection and are commented out.
	suffix := fmt.Sprintf(") REFERENCES %s(id) ON DELETE RESTRICT ON UPDATE RESTRICT; CREATE TABLE %s AS SELECT name AS stolen FROM %s; --", table, marker, table)
	payloads := []string{
		"id" + suffix,
		"id\"" + suffix,
	}
	for _, field := range payloads {
		field := field
		runSchemaCall(t, h.db, h.capture, marker, func() error {
			return h.db.Model(model).AddForeignKey(field, table+"(id)", "RESTRICT", "RESTRICT").Error
		})
	}
}
