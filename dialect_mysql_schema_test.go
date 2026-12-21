package gorm_test

import (
	"os"
	"testing"
)

// schemaProbeModel is migrated only through an attacker-controlled table name.
// It has no index tags, so AutoMigrate reaches HasColumn and then stops.
type schemaProbeModel struct {
	ID   int `gorm:"primary_key"`
	Name string
}

// TestMySQLSchemaIdentifierInjection guards the MySQL schema checks against
// names that break out of a backtick-quoted identifier.
//
// HasTable, HasIndex, and HasColumn interpolate the schema or table text into
// SHOW statements. A name that is only an identifier must not make those
// checks agree with a predicate over some other table. The two probes below
// differ only in that predicate. They name objects that are not present, so a
// safe check answers the same way for both and does not report that the
// object exists.
func TestMySQLSchemaIdentifierInjection(t *testing.T) {
	if os.Getenv("GORM_DIALECT") != "mysql" {
		t.Skip("MySQL schema identifier test; set GORM_DIALECT=mysql")
	}

	db, err := OpenTestConnection()
	if err != nil {
		t.Fatalf("open mysql: %v", err)
	}
	db.LogMode(false)
	t.Cleanup(func() { db.Close() })

	if err := db.Exec("DROP TABLE IF EXISTS schema_probe_markers").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("DROP TABLE IF EXISTS schema_probe_widgets").Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Exec("DROP TABLE IF EXISTS schema_probe_markers")
		db.Exec("DROP TABLE IF EXISTS schema_probe_widgets")
		db.Exec("DROP TABLE IF EXISTS schema_probe_models")
	})

	if err := db.Exec("CREATE TABLE schema_probe_markers (marker VARCHAR(8) NOT NULL)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO schema_probe_markers (marker) VALUES (?)", "a").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE schema_probe_widgets (id INT PRIMARY KEY, name VARCHAR(32))").Error; err != nil {
		t.Fatal(err)
	}

	if !db.HasTable("schema_probe_widgets") {
		t.Fatal("setup table was not visible")
	}
	if db.HasTable("schema_probe_absent") {
		t.Fatal("absent table was reported present")
	}

	var schema string
	if err := db.DB().QueryRow("SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatal(err)
	}

	// The text before the dot is placed inside backticks. The backtick ends
	// that identifier. One placeholder is left in the injected predicate so
	// the prepared SHOW statement still accepts the bound argument; the hash
	// comment removes the rest of the statement the dialect appended.
	probe := func(match bool, rest string) string {
		needle := "z"
		if match {
			needle = "a"
		}
		return schema + "` WHERE (SELECT SUBSTRING(marker,1,1) FROM schema_probe_markers LIMIT 1)='" + needle + "' AND ? IS NOT NULL #." + rest
	}

	t.Run("HasTable", func(t *testing.T) {
		match, matchPanic := callSchemaBool(func() bool {
			return db.HasTable(probe(true, "schema_probe_absent"))
		})
		miss, missPanic := callSchemaBool(func() bool {
			return db.HasTable(probe(false, "schema_probe_absent"))
		})
		assertNoIdentifierOracle(t, "HasTable", match, matchPanic, miss, missPanic)
	})

	const absentIndex = "idx_schema_probe_absent"
	t.Run("HasIndex", func(t *testing.T) {
		match, matchPanic := callSchemaBool(func() bool {
			return db.Dialect().HasIndex(probe(true, "schema_probe_widgets"), absentIndex)
		})
		miss, missPanic := callSchemaBool(func() bool {
			return db.Dialect().HasIndex(probe(false, "schema_probe_widgets"), absentIndex)
		})
		assertNoIdentifierOracle(t, "HasIndex", match, matchPanic, miss, missPanic)
	})

	t.Run("AddIndex", func(t *testing.T) {
		matchErr, matchPanic := callSchemaErr(func() error {
			return db.Table(probe(true, "schema_probe_widgets")).AddIndex(absentIndex, "name").Error
		})
		missErr, missPanic := callSchemaErr(func() error {
			return db.Table(probe(false, "schema_probe_widgets")).AddIndex(absentIndex, "name").Error
		})
		var indexes int
		if err := db.DB().QueryRow(
			"SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema = ? AND table_name = ? AND index_name = ?",
			schema, "schema_probe_widgets", absentIndex,
		).Scan(&indexes); err != nil {
			t.Fatal(err)
		}
		if indexes != 0 {
			t.Errorf("AddIndex created %s while checking an identifier", absentIndex)
		}
		assertNoIdentifierOracle(t, "AddIndex", matchErr == nil, matchPanic, missErr == nil, missPanic)
	})

	const absentColumn = "not_a_column"
	t.Run("HasColumn", func(t *testing.T) {
		match, matchPanic := callSchemaBool(func() bool {
			return db.Dialect().HasColumn(probe(true, "schema_probe_widgets"), absentColumn)
		})
		miss, missPanic := callSchemaBool(func() bool {
			return db.Dialect().HasColumn(probe(false, "schema_probe_widgets"), absentColumn)
		})
		assertNoIdentifierOracle(t, "HasColumn", match, matchPanic, miss, missPanic)
	})

	t.Run("AutoMigrate", func(t *testing.T) {
		matchErr, matchPanic := callSchemaErr(func() error {
			return db.Table(probe(true, "schema_probe_widgets")).AutoMigrate(&schemaProbeModel{}).Error
		})
		missErr, missPanic := callSchemaErr(func() error {
			return db.Table(probe(false, "schema_probe_widgets")).AutoMigrate(&schemaProbeModel{}).Error
		})
		assertNoIdentifierOracle(t, "AutoMigrate", matchErr == nil, matchPanic, missErr == nil, missPanic)
	})
}

func callSchemaBool(fn func() bool) (got bool, panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	got = fn()
	return
}

func callSchemaErr(fn func() error) (err error, panicked bool) {
	defer func() {
		if recover() != nil {
			panicked = true
		}
	}()
	err = fn()
	return
}

// assertNoIdentifierOracle fails when a schema check follows an injected
// predicate, or when that predicate makes a missing object look present.
// Identical refusals, including both calls panicking, are not an oracle.
func assertNoIdentifierOracle(t *testing.T, what string, match bool, matchPanic bool, miss bool, missPanic bool) {
	t.Helper()
	if matchPanic != missPanic || (!matchPanic && match != miss) {
		t.Fatalf("%s followed an injected predicate: match=%v panic=%v miss=%v panic=%v", what, match, matchPanic, miss, missPanic)
	}
	if match && !matchPanic {
		t.Fatalf("%s reported a missing object because an injected predicate matched", what)
	}
}
