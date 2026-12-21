package gorm_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jinzhu/gorm"
	_ "github.com/jinzhu/gorm/dialects/sqlite"
)

// selectPlaceholderRecord is a stand-in for any model an application queries.
// The column list under test is supplied by the caller, the way a request
// parameter is passed to Select or Pluck.
type selectPlaceholderRecord struct {
	Name string
}

// openSelectPlaceholderDB opens a real sqlite database so query building runs
// through the same callback path as a service handling a request.
func openSelectPlaceholderDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(os.TempDir(), fmt.Sprintf("gorm-select-placeholder-%s.db", t.Name()))
	os.Remove(dsn)
	t.Cleanup(func() { os.Remove(dsn) })

	db, err := gorm.Open("sqlite3", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	db.LogMode(false)
	db.DB().SetMaxOpenConns(1)
	if err := db.AutoMigrate(&selectPlaceholderRecord{}).Error; err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Create(&selectPlaceholderRecord{Name: "kept"}).Error; err != nil {
		t.Fatalf("seed: %v", err)
	}
	return db
}

// callDB runs a query the way a request handler would. A panic here is the
// process crash the library must not raise.
func callDB(fn func() *gorm.DB) (result *gorm.DB, panicked interface{}) {
	defer func() { panicked = recover() }()
	result = fn()
	return result, nil
}

func requireNoPanicAndError(t *testing.T, result *gorm.DB, panicked interface{}) {
	t.Helper()
	if panicked != nil {
		t.Fatalf("building the query panicked: %v", panicked)
	}
	if result == nil || result.Error == nil {
		t.Fatal("unmatched placeholder completed without an error")
	}
}

func TestSelectUnmatchedPlaceholderDoesNotPanic(t *testing.T) {
	db := openSelectPlaceholderDB(t)

	cases := []struct {
		name string
		run  func(db *gorm.DB) *gorm.DB
	}{
		{
			name: "single question mark and no arguments",
			run: func(db *gorm.DB) *gorm.DB {
				var out []selectPlaceholderRecord
				return db.Select("?").Find(&out)
			},
		},
		{
			name: "more question marks than arguments",
			run: func(db *gorm.DB) *gorm.DB {
				var out []selectPlaceholderRecord
				return db.Select("?, ?", "only-one").Find(&out)
			},
		},
		{
			name: "question mark in a select list",
			run: func(db *gorm.DB) *gorm.DB {
				var out []selectPlaceholderRecord
				return db.Select([]string{"name", "?"}).Find(&out)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result, panicked := callDB(func() *gorm.DB { return tc.run(db) })
			requireNoPanicAndError(t, result, panicked)

			var out []selectPlaceholderRecord
			if err := db.Select("name").Find(&out).Error; err != nil {
				t.Fatalf("connection unusable after unmatched select placeholder: %v", err)
			}
		})
	}
}

func TestPluckUnmatchedPlaceholderDoesNotPanic(t *testing.T) {
	db := openSelectPlaceholderDB(t)

	t.Run("column is a question mark", func(t *testing.T) {
		result, panicked := callDB(func() *gorm.DB {
			var names []string
			return db.Pluck("?", &names)
		})
		requireNoPanicAndError(t, result, panicked)
	})

	t.Run("existing select already projects the plucked column and has an extra placeholder", func(t *testing.T) {
		result, panicked := callDB(func() *gorm.DB {
			var names []string
			return db.Select("lower(?) as name").Pluck("name", &names)
		})
		requireNoPanicAndError(t, result, panicked)
	})

	var names []string
	if err := db.Model(&selectPlaceholderRecord{}).Pluck("name", &names).Error; err != nil {
		t.Fatalf("connection unusable after unmatched pluck placeholder: %v", err)
	}
	if len(names) != 1 || names[0] != "kept" {
		t.Fatalf("later pluck failed to read the stored column, got %#v", names)
	}
}

func TestSelectUnmatchedPlaceholderDoesNotAbortTransaction(t *testing.T) {
	db := openSelectPlaceholderDB(t)
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatalf("begin: %v", tx.Error)
	}

	result, panicked := callDB(func() *gorm.DB {
		var out []selectPlaceholderRecord
		return tx.Select("?").Find(&out)
	})
	if panicked != nil {
		t.Fatalf("building the query panicked after the transaction callback recovered: %v", panicked)
	}
	if result == nil || result.Error == nil {
		t.Fatal("unmatched placeholder completed without an error")
	}

	// The panic handler rolls the transaction back and then panics again.
	// Refusing the query must leave that transaction with the caller.
	var stillThere []selectPlaceholderRecord
	if err := tx.Model(&selectPlaceholderRecord{}).Where("name = ?", "kept").Find(&stillThere).Error; err != nil {
		t.Fatalf("transaction was rolled back before the caller handled the error: %v", err)
	}
	if len(stillThere) != 1 {
		t.Fatalf("transaction could not read the row it started with, got %#v", stillThere)
	}
	if err := tx.Rollback().Error; err != nil {
		t.Fatalf("caller could not roll the transaction back: %v", err)
	}
}

func TestSelectMatchedPlaceholderStillQueries(t *testing.T) {
	db := openSelectPlaceholderDB(t)
	var got []selectPlaceholderRecord
	result, panicked := callDB(func() *gorm.DB {
		return db.Select("? AS name", "kept").Find(&got)
	})
	if panicked != nil {
		t.Fatalf("matched placeholder panicked: %v", panicked)
	}
	if result.Error != nil {
		t.Fatalf("matched placeholder returned an error: %v", result.Error)
	}
	if len(got) != 1 || got[0].Name != "kept" {
		t.Fatalf("matched placeholder was not applied, got %#v", got)
	}
}

func TestWhereUnmatchedPlaceholderDoesNotPanic(t *testing.T) {
	db := openSelectPlaceholderDB(t)
	var out []selectPlaceholderRecord
	result, panicked := callDB(func() *gorm.DB {
		return db.Where("name = ? AND name = ?", "kept").Find(&out)
	})
	requireNoPanicAndError(t, result, panicked)
}
