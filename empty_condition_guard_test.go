package gorm_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jinzhu/gorm"
	_ "github.com/jinzhu/gorm/dialects/sqlite"
)

// guardRow has no deleted-at column, so an unscoped write with no caller
// predicate changes every row.
type guardRow struct {
	ID    int `gorm:"primary_key"`
	Name  string
	Score int
}

// guardSoftRow uses GORM's soft-delete column. The automatic deleted-at
// predicate must not count as the caller's filter.
type guardSoftRow struct {
	ID        int `gorm:"primary_key"`
	Name      string
	DeletedAt *time.Time
}

// guardFilter is a request-shaped struct. All-zero fields add no predicate.
type guardFilter struct {
	Name  string
	Score int
}

type emptyCondition struct {
	name  string
	apply func(*gorm.DB) *gorm.DB
	// inline is passed to Delete's where argument when non-nil.
	// Or and Not are not inline where arguments.
	inline    interface{}
	hasInline bool
}

func emptyConditions() []emptyCondition {
	return []emptyCondition{
		{name: "where empty string", apply: func(db *gorm.DB) *gorm.DB { return db.Where("") }, inline: "", hasInline: true},
		{name: "where empty string with unused arg", apply: func(db *gorm.DB) *gorm.DB { return db.Where("", "ignored") }, inline: "", hasInline: false},
		{name: "or empty string", apply: func(db *gorm.DB) *gorm.DB { return db.Or("") }},
		{name: "not empty string", apply: func(db *gorm.DB) *gorm.DB { return db.Not("") }},
		{name: "where empty map", apply: func(db *gorm.DB) *gorm.DB { return db.Where(map[string]interface{}{}) }, inline: map[string]interface{}{}, hasInline: true},
		{name: "or empty map", apply: func(db *gorm.DB) *gorm.DB { return db.Or(map[string]interface{}{}) }},
		{name: "not empty map", apply: func(db *gorm.DB) *gorm.DB { return db.Not(map[string]interface{}{}) }},
		{name: "where nil map", apply: func(db *gorm.DB) *gorm.DB { return db.Where(map[string]interface{}(nil)) }, inline: map[string]interface{}(nil), hasInline: true},
		{name: "where zero struct", apply: func(db *gorm.DB) *gorm.DB { return db.Where(guardFilter{}) }, inline: guardFilter{}, hasInline: true},
		{name: "where zero struct pointer", apply: func(db *gorm.DB) *gorm.DB { return db.Where(&guardFilter{}) }, inline: &guardFilter{}, hasInline: true},
		{name: "where zero model struct", apply: func(db *gorm.DB) *gorm.DB { return db.Where(&guardRow{}) }, inline: &guardRow{}, hasInline: true},
		{name: "or zero struct", apply: func(db *gorm.DB) *gorm.DB { return db.Or(guardFilter{}) }},
		{name: "not zero struct", apply: func(db *gorm.DB) *gorm.DB { return db.Not(&guardFilter{}) }},
		{name: "not empty int slice", apply: func(db *gorm.DB) *gorm.DB { return db.Not([]int{}) }},
		{name: "not empty string slice", apply: func(db *gorm.DB) *gorm.DB { return db.Not([]string{}) }},
		{name: "not empty interface slice", apply: func(db *gorm.DB) *gorm.DB { return db.Not([]interface{}{}) }},
	}
}

func openBlockedDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open("sqlite3", filepath.Join(t.TempDir(), "guard.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.DB().SetMaxOpenConns(1)
	db.LogMode(false)
	db.BlockGlobalUpdate(true)
	if err := db.AutoMigrate(&guardRow{}, &guardSoftRow{}).Error; err != nil {
		t.Fatalf("migrate: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func clearTable(t *testing.T, db *gorm.DB, model interface{}) {
	t.Helper()
	table := db.NewScope(model).TableName()
	if err := db.Exec("DELETE FROM " + table).Error; err != nil {
		t.Fatalf("clear %s: %v", table, err)
	}
}

func seedGuardRows(t *testing.T, db *gorm.DB) (guardRow, guardRow) {
	t.Helper()
	clearTable(t, db, &guardRow{})
	alpha := guardRow{Name: "alpha", Score: 1}
	beta := guardRow{Name: "beta", Score: 2}
	if err := db.Create(&alpha).Error; err != nil {
		t.Fatalf("seed alpha: %v", err)
	}
	if err := db.Create(&beta).Error; err != nil {
		t.Fatalf("seed beta: %v", err)
	}
	return alpha, beta
}

func seedSoftRows(t *testing.T, db *gorm.DB) (live1, live2, gone guardSoftRow) {
	t.Helper()
	clearTable(t, db, &guardSoftRow{})
	live1 = guardSoftRow{Name: "live-1"}
	live2 = guardSoftRow{Name: "live-2"}
	gone = guardSoftRow{Name: "already-gone"}
	for _, row := range []*guardSoftRow{&live1, &live2, &gone} {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("seed soft: %v", err)
		}
	}
	if err := db.Where("id = ?", gone.ID).Delete(&guardSoftRow{}).Error; err != nil {
		t.Fatalf("pre-delete: %v", err)
	}
	if err := db.Unscoped().First(&gone, gone.ID).Error; err != nil {
		t.Fatalf("reread pre-deleted: %v", err)
	}
	return live1, live2, gone
}

func assertGuardRows(t *testing.T, db *gorm.DB, want ...guardRow) {
	t.Helper()
	var got []guardRow
	if err := db.Order("id").Find(&got).Error; err != nil {
		t.Fatalf("read rows: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("row count = %d, want %d (%+v)", len(got), len(want), got)
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Name != want[i].Name || got[i].Score != want[i].Score {
			t.Fatalf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func assertSoftRows(t *testing.T, db *gorm.DB, live1, live2, gone guardSoftRow) {
	t.Helper()
	var live []guardSoftRow
	if err := db.Order("id").Find(&live).Error; err != nil {
		t.Fatalf("read live rows: %v", err)
	}
	if len(live) != 2 || live[0].ID != live1.ID || live[0].Name != live1.Name || live[1].ID != live2.ID || live[1].Name != live2.Name {
		t.Fatalf("live rows = %+v, want %+v and %+v", live, live1, live2)
	}
	var still guardSoftRow
	if err := db.Unscoped().First(&still, gone.ID).Error; err != nil {
		t.Fatalf("read pre-deleted row: %v", err)
	}
	if still.Name != gone.Name || still.DeletedAt == nil || gone.DeletedAt == nil || !still.DeletedAt.Equal(*gone.DeletedAt) {
		t.Fatalf("pre-deleted row = %+v, want name %q deleted at %v", still, gone.Name, gone.DeletedAt)
	}
}

func requireRejected(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Errorf("write with no caller predicate was accepted")
	}
}

// TestBlockGlobalUpdateEmptyConditionsDoNotWrite checks that enabling the
// global write guard rejects updates and deletes whose Where, Or, or Not
// values produce no caller SQL predicate, and that no row changes.
func TestBlockGlobalUpdateEmptyConditionsDoNotWrite(t *testing.T) {
	db := openBlockedDB(t)

	for _, tc := range emptyConditions() {
		tc := tc
		t.Run("update/"+tc.name, func(t *testing.T) {
			alpha, beta := seedGuardRows(t, db)
			err := tc.apply(db.Model(&guardRow{})).Update("name", "pwned").Error
			requireRejected(t, err)
			assertGuardRows(t, db, alpha, beta)
		})
		t.Run("updates/"+tc.name, func(t *testing.T) {
			alpha, beta := seedGuardRows(t, db)
			err := tc.apply(db.Model(&guardRow{})).Updates(map[string]interface{}{"name": "pwned", "score": 9}).Error
			requireRejected(t, err)
			assertGuardRows(t, db, alpha, beta)
		})
		t.Run("delete/"+tc.name, func(t *testing.T) {
			alpha, beta := seedGuardRows(t, db)
			err := tc.apply(db).Delete(&guardRow{}).Error
			requireRejected(t, err)
			assertGuardRows(t, db, alpha, beta)
		})
		t.Run("soft-update/"+tc.name, func(t *testing.T) {
			live1, live2, gone := seedSoftRows(t, db)
			err := tc.apply(db.Model(&guardSoftRow{})).Update("name", "pwned").Error
			requireRejected(t, err)
			assertSoftRows(t, db, live1, live2, gone)
		})
		t.Run("soft-delete/"+tc.name, func(t *testing.T) {
			live1, live2, gone := seedSoftRows(t, db)
			err := tc.apply(db).Delete(&guardSoftRow{}).Error
			requireRejected(t, err)
			assertSoftRows(t, db, live1, live2, gone)
		})
		if tc.hasInline {
			t.Run("inline-delete/"+tc.name, func(t *testing.T) {
				alpha, beta := seedGuardRows(t, db)
				err := db.Delete(&guardRow{}, tc.inline).Error
				requireRejected(t, err)
				assertGuardRows(t, db, alpha, beta)
			})
			t.Run("inline-soft-delete/"+tc.name, func(t *testing.T) {
				live1, live2, gone := seedSoftRows(t, db)
				err := db.Delete(&guardSoftRow{}, tc.inline).Error
				requireRejected(t, err)
				assertSoftRows(t, db, live1, live2, gone)
			})
		}
	}

	t.Run("update column where empty string", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&guardRow{}).Where("").UpdateColumns(map[string]interface{}{"name": "pwned"}).Error
		requireRejected(t, err)
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("no condition update is rejected", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&guardRow{}).Update("name", "pwned").Error
		requireRejected(t, err)
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("no condition delete is rejected", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Delete(&guardRow{}).Error
		requireRejected(t, err)
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("no condition soft delete is rejected", func(t *testing.T) {
		live1, live2, gone := seedSoftRows(t, db)
		err := db.Delete(&guardSoftRow{}).Error
		requireRejected(t, err)
		assertSoftRows(t, db, live1, live2, gone)
	})

	t.Run("string predicate updates only the match", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&guardRow{}).Where("name = ?", "alpha").Update("name", "renamed").Error
		if err != nil {
			t.Fatalf("matching predicate: %v", err)
		}
		alpha.Name = "renamed"
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("map predicate updates only the match", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&guardRow{}).Where(map[string]interface{}{"name": "beta"}).Updates(map[string]interface{}{"score": 7}).Error
		if err != nil {
			t.Fatalf("matching map: %v", err)
		}
		beta.Score = 7
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("struct predicate updates only the match", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&guardRow{}).Where(&guardRow{Name: "alpha"}).Update("score", 4).Error
		if err != nil {
			t.Fatalf("matching struct: %v", err)
		}
		alpha.Score = 4
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("real predicate with empty or updates only the match", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&guardRow{}).Where("name = ?", "alpha").Or("").Update("name", "renamed").Error
		if err != nil {
			t.Fatalf("predicate plus empty or: %v", err)
		}
		alpha.Name = "renamed"
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("primary key limits update despite empty where", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Model(&alpha).Where("").Update("name", "renamed").Error
		if err != nil {
			t.Fatalf("primary key update: %v", err)
		}
		alpha.Name = "renamed"
		assertGuardRows(t, db, alpha, beta)
	})

	t.Run("primary key limits delete despite empty where", func(t *testing.T) {
		alpha, beta := seedGuardRows(t, db)
		err := db.Where("").Delete(&alpha).Error
		if err != nil {
			t.Fatalf("primary key delete: %v", err)
		}
		assertGuardRows(t, db, beta)
	})

	t.Run("primary key limits soft delete despite empty where", func(t *testing.T) {
		live1, live2, gone := seedSoftRows(t, db)
		err := db.Where(map[string]interface{}{}).Delete(&live1).Error
		if err != nil {
			t.Fatalf("primary key soft delete: %v", err)
		}
		if err := db.First(&guardSoftRow{}, live1.ID).Error; err == nil {
			t.Fatal("targeted soft-deleted row is still visible")
		}
		var remaining []guardSoftRow
		if err := db.Order("id").Find(&remaining).Error; err != nil {
			t.Fatal(err)
		}
		if len(remaining) != 1 || remaining[0].ID != live2.ID || remaining[0].Name != live2.Name {
			t.Fatalf("remaining live rows = %+v", remaining)
		}
		var still guardSoftRow
		if err := db.Unscoped().First(&still, gone.ID).Error; err != nil {
			t.Fatal(err)
		}
		if still.Name != gone.Name || still.DeletedAt == nil || !still.DeletedAt.Equal(*gone.DeletedAt) {
			t.Fatalf("pre-deleted row changed: %+v", still)
		}
	})
}
