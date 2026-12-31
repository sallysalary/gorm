package gorm_test

import (
	"sync"
	"testing"
	"time"

	"github.com/jinzhu/gorm"
)

type ModelA struct {
	gorm.Model
	Name string

	ModelCs []ModelC `gorm:"foreignkey:OtherAID"`
}

type ModelB struct {
	gorm.Model
	Name string

	ModelCs []ModelC `gorm:"foreignkey:OtherBID"`
}

type ModelC struct {
	gorm.Model
	Name string

	OtherAID uint64
	OtherA   *ModelA `gorm:"foreignkey:OtherAID"`
	OtherBID uint64
	OtherB   *ModelB `gorm:"foreignkey:OtherBID"`
}

type RequestModel struct {
	Name     string
	Children []ChildModel `gorm:"foreignkey:ParentID"`
}

type ChildModel struct {
	ID       string
	ParentID string
	Name     string
}

type ResponseModel struct {
	gorm.Model
	RequestModel
}

// This test will try to cause a race condition on the model's foreignkey metadata
func TestModelStructRaceSameModel(t *testing.T) {
	// use a WaitGroup to execute as much in-sync as possible
	// it's more likely to hit a race condition than without
	n := 32
	start := sync.WaitGroup{}
	start.Add(n)

	// use another WaitGroup to know when the test is done
	done := sync.WaitGroup{}
	done.Add(n)

	for i := 0; i < n; i++ {
		go func() {
			start.Wait()

			// call GetStructFields, this had a race condition before we fixed it
			DB.NewScope(&ModelA{}).GetStructFields()

			done.Done()
		}()

		start.Done()
	}

	done.Wait()
}

// This test will try to cause a race condition on the model's foreignkey metadata
func TestModelStructRaceDifferentModel(t *testing.T) {
	// use a WaitGroup to execute as much in-sync as possible
	// it's more likely to hit a race condition than without
	n := 32
	start := sync.WaitGroup{}
	start.Add(n)

	// use another WaitGroup to know when the test is done
	done := sync.WaitGroup{}
	done.Add(n)

	for i := 0; i < n; i++ {
		i := i
		go func() {
			start.Wait()

			// call GetStructFields, this had a race condition before we fixed it
			if i%2 == 0 {
				DB.NewScope(&ModelA{}).GetStructFields()
			} else {
				DB.NewScope(&ModelB{}).GetStructFields()
			}

			done.Done()
		}()

		start.Done()
	}

	done.Wait()
}

func TestModelStructEmbeddedHasMany(t *testing.T) {
	fields := DB.NewScope(&ResponseModel{}).GetStructFields()

	var childrenField *gorm.StructField

	for i := 0; i < len(fields); i++ {
		field := fields[i]

		if field != nil && field.Name == "Children" {
			childrenField = field
		}
	}

	if childrenField == nil {
		t.Error("childrenField should not be nil")
		return
	}

	if childrenField.Relationship == nil {
		t.Error("childrenField.Relation should not be nil")
		return
	}

	expected := "has_many"
	actual := childrenField.Relationship.Kind

	if actual != expected {
		t.Errorf("childrenField.Relationship.Kind should be %v, but was %v", expected, actual)
	}
}

// tableNameGate blocks the first TableName call, which happens while the
// model's associations are being set up.
type tableNameGate struct {
	once    sync.Once
	entered chan struct{}
	release chan struct{}
	table   string
}

func (g *tableNameGate) TableName() string {
	if g == nil {
		return ""
	}
	g.once.Do(func() {
		close(g.entered)
		<-g.release
	})
	return g.table
}

type firstLoadOwner struct {
	ID   uint
	Name string
}

type firstLoadNote struct {
	ID        uint
	Body      string
	OwnerID   uint
	OwnerType string
}

type firstLoadCreateItem struct {
	ID      uint
	Name    string
	OwnerID uint
	Owner   firstLoadOwner
	Notes   []firstLoadNote `gorm:"polymorphic:Owner"`
	gate    *tableNameGate  `gorm:"-"`
}

func (m firstLoadCreateItem) TableName() string {
	if m.gate != nil {
		return m.gate.TableName()
	}
	return "first_load_create_items"
}

type firstLoadSaveNote struct {
	ID        uint
	Body      string
	OwnerID   uint
	OwnerType string
}

type firstLoadSaveItem struct {
	ID      uint
	Name    string
	OwnerID uint
	Owner   firstLoadOwner
	Notes   []firstLoadSaveNote `gorm:"polymorphic:Owner"`
	gate    *tableNameGate      `gorm:"-"`
}

func (m firstLoadSaveItem) TableName() string {
	if m.gate != nil {
		return m.gate.TableName()
	}
	return "first_load_save_items"
}

// TestCreateKeepsBelongsToForeignKeyWhenModelIsFirstLoaded persists the owner id
// when Create runs while that model is being registered for the first time.
func TestCreateKeepsBelongsToForeignKeyWhenModelIsFirstLoaded(t *testing.T) {
	assertBelongsToForeignKeyDuringFirstLoad(t, "first_load_create_items", "first_load_create_notes", func(db *gorm.DB, name string, ownerID uint, gate *tableNameGate) (uint, error) {
		item := firstLoadCreateItem{
			Name:  name,
			Owner: firstLoadOwner{ID: ownerID, Name: "owner"},
			gate:  gate,
		}
		err := db.Create(&item).Error
		return item.ID, err
	})
}

// TestSaveKeepsBelongsToForeignKeyWhenModelIsFirstLoaded persists the owner id
// when Save inserts while that model is being registered for the first time.
func TestSaveKeepsBelongsToForeignKeyWhenModelIsFirstLoaded(t *testing.T) {
	assertBelongsToForeignKeyDuringFirstLoad(t, "first_load_save_items", "first_load_save_notes", func(db *gorm.DB, name string, ownerID uint, gate *tableNameGate) (uint, error) {
		item := firstLoadSaveItem{
			Name:  name,
			Owner: firstLoadOwner{ID: ownerID, Name: "owner"},
			gate:  gate,
		}
		err := db.Save(&item).Error
		return item.ID, err
	})
}

func assertBelongsToForeignKeyDuringFirstLoad(t *testing.T, itemTable, noteTable string, write func(db *gorm.DB, name string, ownerID uint, gate *tableNameGate) (uint, error)) {
	t.Helper()

	const ownerID uint = 42
	if err := DB.Exec("DROP TABLE IF EXISTS " + itemTable).Error; err != nil {
		t.Fatalf("drop %s: %v", itemTable, err)
	}
	if err := DB.Exec("DROP TABLE IF EXISTS " + noteTable).Error; err != nil {
		t.Fatalf("drop %s: %v", noteTable, err)
	}
	if err := DB.Exec("CREATE TABLE " + itemTable + " (id integer primary key, name varchar(255), owner_id integer)").Error; err != nil {
		t.Fatalf("create %s: %v", itemTable, err)
	}
	if err := DB.Exec("CREATE TABLE " + noteTable + " (id integer primary key, body varchar(255), owner_id integer, owner_type varchar(255))").Error; err != nil {
		t.Fatalf("create %s: %v", noteTable, err)
	}

	gate := &tableNameGate{
		entered: make(chan struct{}),
		release: make(chan struct{}),
		table:   itemTable,
	}
	passedCopy := make(chan struct{})
	callbackName := "gorm_test:owner_key_copied_" + itemTable
	DB.Callback().Create().After("gorm:save_before_associations").Register(callbackName, func(scope *gorm.Scope) {
		switch item := scope.Value.(type) {
		case *firstLoadCreateItem:
			if item.Name == "second" {
				close(passedCopy)
			}
		case *firstLoadSaveItem:
			if item.Name == "second" {
				close(passedCopy)
			}
		}
	})
	defer DB.Callback().Create().Remove(callbackName)

	session := DB.Set("gorm:association_autoupdate", false).Set("gorm:association_autocreate", false)

	type writeResult struct {
		id  uint
		err error
	}
	firstDone := make(chan writeResult, 1)
	go func() {
		id, err := write(session, "first", ownerID, gate)
		firstDone <- writeResult{id: id, err: err}
	}()

	select {
	case <-gate.entered:
	case result := <-firstDone:
		t.Fatalf("schema setup finished before TableName stalled: %v", result.err)
	case <-time.After(5 * time.Second):
		t.Fatal("schema setup never reached association TableName")
	}

	secondDone := make(chan writeResult, 1)
	go func() {
		id, err := write(session, "second", ownerID, gate)
		secondDone <- writeResult{id: id, err: err}
	}()

	select {
	case <-passedCopy:
	case <-time.After(2 * time.Second):
	}
	close(gate.release)

	first := <-firstDone
	if first.err != nil {
		t.Fatalf("first write: %v", first.err)
	}
	second := <-secondDone
	if second.err != nil {
		t.Fatalf("second write: %v", second.err)
	}

	var storedOwnerID uint
	if err := DB.Raw("SELECT owner_id FROM "+itemTable+" WHERE id = ?", second.id).Row().Scan(&storedOwnerID); err != nil {
		t.Fatalf("read stored owner id: %v", err)
	}
	if storedOwnerID != ownerID {
		var firstOwnerID uint
		if err := DB.Raw("SELECT owner_id FROM "+itemTable+" WHERE id = ?", first.id).Row().Scan(&firstOwnerID); err != nil {
			t.Fatalf("read first owner id: %v", err)
		}
		t.Fatalf("stored owner id = %d, want %d (first write stored %d)", storedOwnerID, ownerID, firstOwnerID)
	}
}
