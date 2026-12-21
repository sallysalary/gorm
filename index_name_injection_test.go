package gorm

import (
	"database/sql"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"testing"

	_ "github.com/jinzhu/gorm/dialects/mysql"
	_ "github.com/jinzhu/gorm/dialects/postgres"
	_ "github.com/jinzhu/gorm/dialects/sqlite"
)

// Index names passed to AddIndex, AddUniqueIndex and RemoveIndex are
// identifiers. A name must not run further statements, and it must not make
// the statement affect a table other than the one the call was given.

type indexAccount struct {
	ID   int
	Name string
}

func (indexAccount) TableName() string { return "accounts" }

type indexDialect struct {
	name       string
	open       func(t *testing.T) *DB
	indexTable func(t *testing.T, db *DB, indexName string) string
}

func openSQLiteIndexDB(t *testing.T) *DB {
	t.Helper()
	dir, err := os.MkdirTemp("", "gorm-index-injection")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	db, err := Open("sqlite3", filepath.Join(dir, "idx.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	return db
}

func openOptionalIndexDB(t *testing.T, dialect, dsn string) *DB {
	t.Helper()
	db, err := Open(dialect, dsn)
	if err != nil {
		t.Skipf("%s is not available: %v", dialect, err)
	}
	if err := db.DB().Ping(); err != nil {
		db.Close()
		t.Skipf("%s is not available: %v", dialect, err)
	}
	return db
}

func sqliteIndexTable(t *testing.T, db *DB, indexName string) string {
	t.Helper()
	var table string
	err := db.DB().QueryRow(
		"SELECT tbl_name FROM sqlite_master WHERE type = 'index' AND name = ?",
		indexName,
	).Scan(&table)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatalf("lookup index %s: %v", indexName, err)
	}
	return table
}

func postgresIndexTable(t *testing.T, db *DB, indexName string) string {
	t.Helper()
	var table string
	err := db.DB().QueryRow(
		"SELECT tablename FROM pg_indexes WHERE indexname = $1 AND schemaname = CURRENT_SCHEMA()",
		indexName,
	).Scan(&table)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatalf("lookup index %s: %v", indexName, err)
	}
	return table
}

func mysqlIndexTable(t *testing.T, db *DB, indexName string) string {
	t.Helper()
	var table string
	err := db.DB().QueryRow(
		"SELECT TABLE_NAME FROM information_schema.STATISTICS WHERE INDEX_NAME = ? AND TABLE_SCHEMA = DATABASE()",
		indexName,
	).Scan(&table)
	if err == sql.ErrNoRows {
		return ""
	}
	if err != nil {
		t.Fatalf("lookup index %s: %v", indexName, err)
	}
	return table
}

func setupIndexTables(t *testing.T, db *DB) {
	t.Helper()
	statements := []string{
		`DROP TABLE IF EXISTS secrets`,
		`DROP TABLE IF EXISTS accounts`,
		`CREATE TABLE accounts (id integer, name text)`,
		`CREATE TABLE secrets (id integer, name text)`,
		`INSERT INTO accounts (id, name) VALUES (1, 'kept')`,
		`INSERT INTO secrets (id, name) VALUES (1, 'secret')`,
		`CREATE INDEX idx_accounts_name ON accounts (name)`,
		`CREATE INDEX idx_secret ON secrets (name)`,
	}
	for _, statement := range statements {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatalf("setup %q: %v", statement, err)
		}
	}
}

func secretCount(t *testing.T, db *DB) int {
	t.Helper()
	var count int
	if err := db.DB().QueryRow("SELECT count(*) FROM secrets").Scan(&count); err != nil {
		t.Fatalf("count secrets: %v", err)
	}
	return count
}

// invoke runs an index call. A driver can return a nil result after a batch,
// and Scope.Exec then panics while reading RowsAffected. The statements have
// already been executed, so the caller still checks the database.
func invoke(fn func()) {
	defer func() { _ = recover() }()
	fn()
}

func localPostgresDSN() string {
	if os.Getenv("GORM_DIALECT") == "postgres" && os.Getenv("GORM_DSN") != "" {
		return os.Getenv("GORM_DSN")
	}
	name := "postgres"
	if current, err := user.Current(); err == nil && current.Username != "" {
		name = current.Username
	}
	return fmt.Sprintf("host=/var/run/postgresql user=%s dbname=gorm sslmode=disable", name)
}

func localMySQLDSN() string {
	if os.Getenv("GORM_DIALECT") == "mysql" && os.Getenv("GORM_DSN") != "" {
		return os.Getenv("GORM_DSN")
	}
	name := "root"
	if current, err := user.Current(); err == nil && current.Username != "" {
		name = current.Username
	}
	return fmt.Sprintf("%s@unix(/run/mysqld/mysqld.sock)/gorm", name)
}

func indexDialects() []indexDialect {
	return []indexDialect{
		{name: "sqlite", open: openSQLiteIndexDB, indexTable: sqliteIndexTable},
		{name: "postgres", open: func(t *testing.T) *DB {
			return openOptionalIndexDB(t, "postgres", localPostgresDSN())
		}, indexTable: postgresIndexTable},
		{name: "mysql", open: func(t *testing.T) *DB {
			return openOptionalIndexDB(t, "mysql", localMySQLDSN())
		}, indexTable: mysqlIndexTable},
	}
}

func withIndexDB(t *testing.T, d indexDialect) *DB {
	t.Helper()
	db := d.open(t)
	t.Cleanup(func() {
		if db != nil {
			db.Close()
		}
	})
	setupIndexTables(t, db)
	return db
}

func batchDialects() []indexDialect {
	var dialects []indexDialect
	for _, d := range indexDialects() {
		// The MySQL driver, as Open is used with its default DSN, does not
		// enable multi-statement queries. MySQL is covered by the tests that
		// change the statement's target inside one statement.
		if d.name == "mysql" {
			continue
		}
		dialects = append(dialects, d)
	}
	return dialects
}

func TestRemoveIndexNameDoesNotRunAppendedStatement(t *testing.T) {
	for _, d := range batchDialects() {
		t.Run(d.name, func(t *testing.T) {
			db := withIndexDB(t, d)
			// The first statement succeeds, so a driver that stops on an error
			// still reaches the DELETE. SQLite and Postgres both embed
			// commonDialect.RemoveIndex, which concatenates this string.
			invoke(func() {
				db.Model(&indexAccount{}).RemoveIndex(`IF EXISTS idx_accounts_name; DELETE FROM secrets;--`)
			})
			if got := secretCount(t, db); got != 1 {
				t.Fatalf("RemoveIndex ran SQL appended to the index name: secrets has %d rows, want 1", got)
			}
		})
	}
}

func TestRemoveIndexNameCannotBreakOutOfItsDelimiter(t *testing.T) {
	for _, d := range indexDialects() {
		t.Run(d.name, func(t *testing.T) {
			db := withIndexDB(t, d)
			var name string
			switch d.name {
			case "mysql":
				// MariaDB treats "#" as a comment. A backtick wrapper that does
				// not escape the backtick ends the identifier here.
				name = "idx_secret` ON secrets #"
			default:
				name = `idx_accounts_name"; DELETE FROM secrets;--`
			}
			invoke(func() {
				db.Model(&indexAccount{}).RemoveIndex(name)
			})
			if got := secretCount(t, db); got != 1 {
				t.Fatalf("RemoveIndex ran SQL hidden by an index-name delimiter: secrets has %d rows, want 1", got)
			}
			kept := "idx_accounts_name"
			if d.name == "mysql" {
				kept = "idx_secret"
			}
			if table := d.indexTable(t, db, kept); table == "" {
				t.Fatalf("RemoveIndex with a delimiter in the name dropped %s", kept)
			}
		})
	}
}

func TestAddIndexNameDoesNotRunAppendedStatement(t *testing.T) {
	for _, d := range batchDialects() {
		t.Run(d.name, func(t *testing.T) {
			db := withIndexDB(t, d)
			invoke(func() {
				db.Model(&indexAccount{}).AddIndex(`created ON accounts(name); DELETE FROM secrets;--`, "name")
			})
			if got := secretCount(t, db); got != 1 {
				t.Fatalf("AddIndex ran SQL appended to the index name: secrets has %d rows, want 1", got)
			}
		})
	}
}

func TestAddUniqueIndexNameDoesNotRunAppendedStatement(t *testing.T) {
	for _, d := range batchDialects() {
		t.Run(d.name, func(t *testing.T) {
			db := withIndexDB(t, d)
			invoke(func() {
				db.Model(&indexAccount{}).AddUniqueIndex(`created ON accounts(name); DELETE FROM secrets;--`, "name")
			})
			if got := secretCount(t, db); got != 1 {
				t.Fatalf("AddUniqueIndex ran SQL appended to the index name: secrets has %d rows, want 1", got)
			}
		})
	}
}

func TestAddIndexNameDoesNotCreateIndexOnAnotherTable(t *testing.T) {
	for _, d := range indexDialects() {
		t.Run(d.name, func(t *testing.T) {
			db := withIndexDB(t, d)
			invoke(func() {
				db.Model(&indexAccount{}).AddIndex(`stolen ON secrets(name) --`, "name")
			})
			if table := d.indexTable(t, db, "stolen"); table != "" {
				t.Fatalf("AddIndex created index stolen on %q; the name changed the statement target", table)
			}
		})
	}
}

func TestMySQLRemoveIndexNameDoesNotTargetAnotherTable(t *testing.T) {
	db := withIndexDB(t, indexDialect{name: "mysql", open: func(t *testing.T) *DB {
		return openOptionalIndexDB(t, "mysql", localMySQLDSN())
	}, indexTable: mysqlIndexTable})
	invoke(func() {
		db.Model(&indexAccount{}).RemoveIndex(`idx_secret ON secrets --`)
	})
	if table := mysqlIndexTable(t, db, "idx_secret"); table != "secrets" {
		t.Fatalf("RemoveIndex dropped idx_secret on %q; the name changed the statement target", table)
	}
	if got := secretCount(t, db); got != 1 {
		t.Fatalf("RemoveIndex changed secrets while dropping an index: %d rows, want 1", got)
	}
}
