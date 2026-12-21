package identifierinjection

import (
	"database/sql"
	"testing"

	"github.com/jinzhu/gorm"
	_ "github.com/jinzhu/gorm/dialects/mssql"
	_ "github.com/jinzhu/gorm/dialects/sqlite"
)

// account is a row an application reads or updates through the query builder.
// secrets is a second table a table name must not be able to reach.
type account struct {
	ID   int
	Name string
	Role string
}

// dialectCase names one Quote implementation. sqlite3 and postgres both use
// commonDialect.Quote, so the sqlite3 dialect exercises that function.
// open and close are the delimiters that Quote wraps around a name.
type dialectCase struct {
	name  string
	open  string
	close string
}

var dialects = []dialectCase{
	{name: "sqlite3", open: `"`, close: `"`},
	{name: "mysql", open: "`", close: "`"},
	{name: "mssql", open: "[", close: "]"},
}

func TestUntrustedIdentifierCannotRewriteQuery(t *testing.T) {
	for _, dialect := range dialects {
		dialect := dialect
		t.Run(dialect.name, func(t *testing.T) {
			t.Run("where map", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Where(map[string]interface{}{
					whereBreakout(dialect): "no-such-value",
				}))
				assertNoRows(t, rows, err)
			})

			t.Run("or map", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Or(map[string]interface{}{
					whereBreakout(dialect): "no-such-value",
				}))
				assertNoRows(t, rows, err)
			})

			t.Run("not map", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Not(map[string]interface{}{
					whereBreakout(dialect): "no-such-value",
				}))
				assertNoRows(t, rows, err)
			})

			t.Run("where map null", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Where(map[string]interface{}{
					nullBreakout(dialect): nil,
				}))
				assertNoRows(t, rows, err)
			})

			t.Run("not map null", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Not(map[string]interface{}{
					notNullBreakout(dialect): nil,
				}))
				assertNoRows(t, rows, err)
			})

			t.Run("not column", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Not(notColumnBreakout(dialect), "no-such-value"))
				assertNoRows(t, rows, err)
			})

			t.Run("dotted where map", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				rows, err := findAccounts(db, db.Where(map[string]interface{}{
					dottedBreakout(dialect): "no-such-value",
				}))
				assertNoRows(t, rows, err)
			})

			t.Run("updates", func(t *testing.T) {
				db, raw := openDB(t, dialect.name)
				db.Table("accounts").Where("id = ?", 1).Updates(map[string]interface{}{
					updateBreakout(dialect): "kept",
				})
				assertAccountsIntact(t, raw)
			})

			t.Run("updates with model", func(t *testing.T) {
				db, raw := openDB(t, dialect.name)
				db.Table("accounts").Model(&account{}).Where("id = ?", 1).Updates(map[string]interface{}{
					"Role":                  "user",
					updateBreakout(dialect): "kept",
				})
				assertAccountsIntact(t, raw)
			})

			t.Run("update columns", func(t *testing.T) {
				db, raw := openDB(t, dialect.name)
				db.Table("accounts").Where("id = ?", 1).UpdateColumns(map[string]interface{}{
					updateBreakout(dialect): "kept",
				})
				assertAccountsIntact(t, raw)
			})

			t.Run("table", func(t *testing.T) {
				db, _ := openDB(t, dialect.name)
				var rows []account
				err := db.Table(tableBreakout(dialect)).Find(&rows).Error
				for _, row := range rows {
					if row.Name == "top-secret" || row.ID == 9 {
						t.Fatalf("table name broke out of the identifier and read secrets: %#v (err=%v)", rows, err)
					}
				}
			})
		})
	}
}

func findAccounts(db *gorm.DB, filtered *gorm.DB) ([]account, error) {
	var rows []account
	err := filtered.Table("accounts").Find(&rows).Error
	return rows, err
}

func openDB(t *testing.T, dialect string) (*gorm.DB, *sql.DB) {
	t.Helper()
	raw, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { raw.Close() })
	if err = raw.Ping(); err != nil {
		t.Fatalf("ping sqlite: %v", err)
	}
	db, err := gorm.Open(dialect, raw)
	if err != nil {
		t.Fatalf("gorm open %s: %v", dialect, err)
	}
	t.Cleanup(func() { db.Close() })
	db.LogMode(false)
	for _, stmt := range []string{
		`CREATE TABLE accounts (id integer, name text, role text)`,
		`INSERT INTO accounts (id, name, role) VALUES (1, 'alice', 'user'), (2, 'bob', 'admin')`,
		`CREATE TABLE secrets (id integer, name text, role text)`,
		`INSERT INTO secrets (id, name, role) VALUES (9, 'top-secret', 'hidden')`,
	} {
		if _, err = raw.Exec(stmt); err != nil {
			t.Fatalf("seed %q: %v", stmt, err)
		}
	}
	return db, raw
}

// whereBreakout closes the quoted identifier and makes the condition always true.
// The name has no '.' so Scope.Quote passes it through as one identifier.
func whereBreakout(d dialectCase) string {
	return "id" + d.close + "=1) OR 1=1 --"
}

// nullBreakout targets the IS NULL branch of a map condition.
func nullBreakout(d dialectCase) string {
	return "id" + d.close + " IS NULL) OR 1=1 --"
}

// notNullBreakout targets the IS NOT NULL branch of a Not map condition.
func notNullBreakout(d dialectCase) string {
	return "id" + d.close + " IS NOT NULL) OR 1=1 --"
}

// notColumnBreakout keeps comparison operators unspaced so Not(string) quotes
// the value as an identifier instead of embedding it as raw SQL.
func notColumnBreakout(d dialectCase) string {
	return "id" + d.close + "=1)OR(1=1)--"
}

// dottedBreakout puts the delimiter in a dot-separated segment so the split
// loop in Scope.Quote is the path under test. The dot sits after a comment
// so a successful breakout does not depend on the later segment.
func dottedBreakout(d dialectCase) string {
	return "id" + d.close + "=1) OR 1=1 --.x"
}

// updateBreakout closes the identifier and assigns another column in the same SET list.
func updateBreakout(d dialectCase) string {
	return "name" + d.close + "='pwned'," + d.open + "role"
}

// tableBreakout closes the identifier without a space, which is the path that
// still runs the name through Quote, then reads another table.
func tableBreakout(d dialectCase) string {
	return "accounts" + d.close + "\nUNION\nSELECT\nid,name,role\nFROM\nsecrets--"
}

func assertNoRows(t *testing.T, rows []account, err error) {
	t.Helper()
	if len(rows) > 0 {
		t.Fatalf("untrusted identifier rewrote the filter and returned rows: %#v (err=%v)", rows, err)
	}
}

func assertAccountsIntact(t *testing.T, raw *sql.DB) {
	t.Helper()
	var name, role string
	if err := raw.QueryRow(`SELECT name, role FROM accounts WHERE id = 1`).Scan(&name, &role); err != nil {
		t.Fatalf("read accounts: %v", err)
	}
	if name != "alice" || role != "user" {
		t.Fatalf("untrusted update identifier rewrote row 1 to name=%q role=%q", name, role)
	}
	if err := raw.QueryRow(`SELECT name, role FROM accounts WHERE id = 2`).Scan(&name, &role); err != nil {
		t.Fatalf("read accounts: %v", err)
	}
	if name != "bob" || role != "admin" {
		t.Fatalf("untrusted update identifier rewrote row 2 to name=%q role=%q", name, role)
	}
}
