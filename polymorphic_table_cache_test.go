package gorm_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/jinzhu/gorm"
)

// These models share one child table and do not set polymorphic_value, so the
// discriminator is the parent model's own table name. They are distinct from
// the models in polymorphic_test.go so this file owns their cache entries.

type polyLeakToy struct {
	Id        int
	Name      string
	OwnerId   int
	OwnerType string
}

type polyLeakBird struct {
	Id   int
	Name string
	Toys []polyLeakToy `gorm:"polymorphic:Owner;"`
}

type polyLeakCat struct {
	Id   int
	Name string
	Toy  polyLeakToy `gorm:"polymorphic:Owner;"`
}

type polyLeakDog struct {
	Id   int
	Name string
	Toys []polyLeakToy `gorm:"polymorphic:Owner;"`
}

func openPolyLeakDB(t *testing.T) *gorm.DB {
	t.Helper()
	path := filepath.Join(os.TempDir(), fmt.Sprintf("gorm-poly-leak-%s.db", t.Name()))
	os.Remove(path)
	db, err := gorm.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		db.Close()
		os.Remove(path)
	})
	db.DB().SetMaxOpenConns(1)
	return db
}

func toyNames(toys []polyLeakToy) map[string]bool {
	names := make(map[string]bool, len(toys))
	for _, toy := range toys {
		names[toy.Name] = true
	}
	return names
}

// TestPolymorphicDiscriminatorIgnoresCallerTableName checks that a table name
// supplied on the first load of a polymorphic model does not become the type
// discriminator for later reads or writes.
//
// The first call is the attack: DB.Table(otherTable) forces model setup while
// the per-call table override is set. Later calls do not pass that override.
// Child rows saved for the parent must stay under the parent's own table name,
// the other type must not see them, and the parent must not see the other type.
func TestPolymorphicDiscriminatorIgnoresCallerTableName(t *testing.T) {
	db := openPolyLeakDB(t)

	// Cache the other type from its own model, with no table override, and
	// remember the discriminator its later queries will use.
	otherTable := db.NewScope(&polyLeakDog{}).TableName()
	if otherTable == "" {
		t.Fatal("other model table name is empty")
	}

	// First load of the victim models. Table() is the only attacker input.
	// The query itself fails because the table does not exist yet; model
	// setup still runs.
	_ = db.Table(otherTable).First(&polyLeakBird{}).Error
	_ = db.Table(otherTable).First(&polyLeakCat{}).Error

	birdTable := db.NewScope(&polyLeakBird{}).TableName()
	catTable := db.NewScope(&polyLeakCat{}).TableName()
	if birdTable == "" || catTable == "" {
		t.Fatal("parent table name is empty")
	}
	if birdTable == otherTable || catTable == otherTable {
		t.Fatalf("fixture collision: bird %q cat %q other %q", birdTable, catTable, otherTable)
	}

	if err := db.AutoMigrate(&polyLeakDog{}, &polyLeakBird{}, &polyLeakCat{}, &polyLeakToy{}).Error; err != nil {
		t.Fatalf("migrate: %v", err)
	}

	const (
		birdID        = 42
		catID         = 43
		saveID        = 100
		catSaveID     = 101
		replaceBirdID = 7
		replaceCatID  = 8
	)

	if err := db.Create(&polyLeakBird{Id: birdID, Name: "bird"}).Error; err != nil {
		t.Fatalf("create bird: %v", err)
	}
	if err := db.Create(&polyLeakDog{Id: birdID, Name: "dog"}).Error; err != nil {
		t.Fatalf("create dog: %v", err)
	}
	if err := db.Create(&polyLeakCat{Id: catID, Name: "cat"}).Error; err != nil {
		t.Fatalf("create cat: %v", err)
	}
	if err := db.Create(&polyLeakDog{Id: catID, Name: "dog-for-cat"}).Error; err != nil {
		t.Fatalf("create dog for cat: %v", err)
	}

	// Rows already stored under each type's own discriminator. Identifiers overlap.
	for _, toy := range []polyLeakToy{
		{Name: "bird-own", OwnerId: birdID, OwnerType: birdTable},
		{Name: "bird-own-2", OwnerId: birdID, OwnerType: birdTable},
		{Name: "bird-other", OwnerId: birdID, OwnerType: otherTable},
		{Name: "cat-own", OwnerId: catID, OwnerType: catTable},
		{Name: "cat-other", OwnerId: catID, OwnerType: otherTable},
	} {
		if err := db.Create(&toy).Error; err != nil {
			t.Fatalf("seed %s: %v", toy.Name, err)
		}
	}

	t.Run("has many preload", func(t *testing.T) {
		var birds []polyLeakBird
		if err := db.Preload("Toys").Find(&birds, "id = ?", birdID).Error; err != nil {
			t.Fatalf("preload birds: %v", err)
		}
		if len(birds) != 1 {
			t.Fatalf("bird rows = %d, want 1", len(birds))
		}
		names := toyNames(birds[0].Toys)
		if !names["bird-own"] || !names["bird-own-2"] || names["bird-other"] {
			t.Fatalf("bird preload = %#v, want only the bird model's own child rows", birds[0].Toys)
		}
	})

	t.Run("has one preload", func(t *testing.T) {
		var cats []polyLeakCat
		if err := db.Preload("Toy").Find(&cats, "id = ?", catID).Error; err != nil {
			t.Fatalf("preload cats: %v", err)
		}
		if len(cats) != 1 {
			t.Fatalf("cat rows = %d, want 1", len(cats))
		}
		if cats[0].Toy.Name != "cat-own" {
			t.Fatalf("cat preload toy = %q, want the cat model's own child row", cats[0].Toy.Name)
		}
	})

	t.Run("has many association find and count", func(t *testing.T) {
		bird := polyLeakBird{Id: birdID, Name: "bird"}
		assoc := db.Model(&bird).Association("Toys")
		if assoc.Error != nil {
			t.Fatalf("association: %v", assoc.Error)
		}
		var got []polyLeakToy
		if err := assoc.Find(&got).Error; err != nil {
			t.Fatalf("association find: %v", err)
		}
		names := toyNames(got)
		if !names["bird-own"] || !names["bird-own-2"] || names["bird-other"] {
			t.Errorf("association find = %#v, want only the bird model's own child rows", got)
		}
		if n := db.Model(&bird).Association("Toys").Count(); n != 2 {
			t.Fatalf("association count = %d, want 2 (the other type's row must not be counted)", n)
		}
	})

	t.Run("has one association find", func(t *testing.T) {
		cat := polyLeakCat{Id: catID, Name: "cat"}
		var got polyLeakToy
		assoc := db.Model(&cat).Association("Toy")
		if assoc.Error != nil {
			t.Fatalf("association: %v", assoc.Error)
		}
		if err := assoc.Find(&got).Error; err != nil {
			t.Fatalf("association find: %v", err)
		}
		if got.Name != "cat-own" {
			t.Fatalf("association find toy = %q, want the cat model's own child row", got.Name)
		}
	})

	t.Run("later table override still uses the model discriminator", func(t *testing.T) {
		alias := birdTable + "_alias"
		if err := db.Exec(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM %s", alias, birdTable)).Error; err != nil {
			t.Fatalf("copy bird table: %v", err)
		}
		var birds []polyLeakBird
		if err := db.Table(alias).Preload("Toys").Find(&birds, "id = ?", birdID).Error; err != nil {
			t.Fatalf("preload through alias: %v", err)
		}
		if len(birds) != 1 {
			t.Fatalf("alias bird rows = %d, want 1", len(birds))
		}
		names := toyNames(birds[0].Toys)
		if !names["bird-own"] || !names["bird-own-2"] || names["bird-other"] {
			t.Fatalf("preload under a later table override = %#v, want the bird model's own child rows", birds[0].Toys)
		}
	})

	t.Run("has many save", func(t *testing.T) {
		bird := polyLeakBird{Id: saveID, Name: "writer", Toys: []polyLeakToy{{Name: "saved-by-bird"}}}
		if err := db.Save(&bird).Error; err != nil {
			t.Fatalf("save bird: %v", err)
		}
		var stored polyLeakToy
		if err := db.Where("name = ?", "saved-by-bird").First(&stored).Error; err != nil {
			t.Fatalf("read saved toy: %v", err)
		}
		if stored.OwnerType != birdTable || stored.OwnerId != saveID {
			t.Errorf("saved child owner_type=%q owner_id=%d, want the bird model's own table name %q and id %d", stored.OwnerType, stored.OwnerId, birdTable, saveID)
		}
		if err := db.Create(&polyLeakDog{Id: saveID, Name: "reader"}).Error; err != nil {
			t.Fatalf("create reading dog: %v", err)
		}
		var dogs []polyLeakDog
		if err := db.Preload("Toys").Find(&dogs, "id = ?", saveID).Error; err != nil {
			t.Fatalf("preload dog: %v", err)
		}
		if len(dogs) != 1 {
			t.Fatalf("dog rows = %d, want 1", len(dogs))
		}
		if toyNames(dogs[0].Toys)["saved-by-bird"] {
			t.Fatalf("other type read the bird's saved child: %#v", dogs[0].Toys)
		}
	})

	t.Run("has one save", func(t *testing.T) {
		cat := polyLeakCat{Id: catSaveID, Name: "writer", Toy: polyLeakToy{Name: "saved-by-cat"}}
		if err := db.Save(&cat).Error; err != nil {
			t.Fatalf("save cat: %v", err)
		}
		var stored polyLeakToy
		if err := db.Where("name = ?", "saved-by-cat").First(&stored).Error; err != nil {
			t.Fatalf("read saved toy: %v", err)
		}
		if stored.OwnerType != catTable || stored.OwnerId != catSaveID {
			t.Errorf("saved child owner_type=%q owner_id=%d, want the cat model's own table name %q and id %d", stored.OwnerType, stored.OwnerId, catTable, catSaveID)
		}
		if err := db.Create(&polyLeakDog{Id: catSaveID, Name: "reader"}).Error; err != nil {
			t.Fatalf("create reading dog: %v", err)
		}
		var dogs []polyLeakDog
		if err := db.Preload("Toys").Find(&dogs, "id = ?", catSaveID).Error; err != nil {
			t.Fatalf("preload dog: %v", err)
		}
		if len(dogs) != 1 {
			t.Fatalf("dog rows = %d, want 1", len(dogs))
		}
		if toyNames(dogs[0].Toys)["saved-by-cat"] {
			t.Fatalf("other type read the cat's saved child: %#v", dogs[0].Toys)
		}
	})

	t.Run("has many replace leaves the other type linked", func(t *testing.T) {
		if err := db.Create(&polyLeakBird{Id: replaceBirdID, Name: "replace"}).Error; err != nil {
			t.Fatalf("create bird: %v", err)
		}
		if err := db.Create(&polyLeakToy{Name: "bird-drop", OwnerId: replaceBirdID, OwnerType: birdTable}).Error; err != nil {
			t.Fatalf("seed own: %v", err)
		}
		if err := db.Create(&polyLeakToy{Name: "bird-keep-other", OwnerId: replaceBirdID, OwnerType: otherTable}).Error; err != nil {
			t.Fatalf("seed other: %v", err)
		}
		alias := birdTable + "_replace_alias"
		if err := db.Exec(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM %s WHERE id = %d", alias, birdTable, replaceBirdID)).Error; err != nil {
			t.Fatalf("copy bird row: %v", err)
		}
		bird := polyLeakBird{Id: replaceBirdID, Name: "replace"}
		assoc := db.Table(alias).Model(&bird).Association("Toys")
		if assoc.Error != nil {
			t.Fatalf("association: %v", assoc.Error)
		}
		if err := assoc.Replace(&polyLeakToy{Name: "bird-replacement"}).Error; err != nil {
			t.Fatalf("replace: %v", err)
		}

		var other polyLeakToy
		if err := db.Where("name = ?", "bird-keep-other").First(&other).Error; err != nil {
			t.Fatalf("read other type row: %v", err)
		}
		if other.OwnerId != replaceBirdID || other.OwnerType != otherTable {
			t.Fatalf("replace changed the other type's row: owner_id=%d owner_type=%q", other.OwnerId, other.OwnerType)
		}
		var dropped polyLeakToy
		if err := db.Where("name = ?", "bird-drop").First(&dropped).Error; err != nil {
			t.Fatalf("read own row: %v", err)
		}
		if dropped.OwnerId == replaceBirdID {
			t.Fatalf("replace left the bird model's own child linked: %#v", dropped)
		}
		var created polyLeakToy
		if err := db.Where("name = ?", "bird-replacement").First(&created).Error; err != nil {
			t.Fatalf("read replacement: %v", err)
		}
		if created.OwnerType != birdTable || created.OwnerId != replaceBirdID {
			t.Fatalf("replacement owner_type=%q owner_id=%d, want the bird model's own table name %q and id %d", created.OwnerType, created.OwnerId, birdTable, replaceBirdID)
		}
	})

	t.Run("has one replace leaves the other type linked", func(t *testing.T) {
		if err := db.Create(&polyLeakCat{Id: replaceCatID, Name: "replace"}).Error; err != nil {
			t.Fatalf("create cat: %v", err)
		}
		if err := db.Create(&polyLeakToy{Name: "cat-drop", OwnerId: replaceCatID, OwnerType: catTable}).Error; err != nil {
			t.Fatalf("seed own: %v", err)
		}
		if err := db.Create(&polyLeakToy{Name: "cat-keep-other", OwnerId: replaceCatID, OwnerType: otherTable}).Error; err != nil {
			t.Fatalf("seed other: %v", err)
		}
		alias := catTable + "_replace_alias"
		if err := db.Exec(fmt.Sprintf("CREATE TABLE %s AS SELECT * FROM %s WHERE id = %d", alias, catTable, replaceCatID)).Error; err != nil {
			t.Fatalf("copy cat row: %v", err)
		}
		cat := polyLeakCat{Id: replaceCatID, Name: "replace"}
		assoc := db.Table(alias).Model(&cat).Association("Toy")
		if assoc.Error != nil {
			t.Fatalf("association: %v", assoc.Error)
		}
		if err := assoc.Replace(&polyLeakToy{Name: "cat-replacement"}).Error; err != nil {
			t.Fatalf("replace: %v", err)
		}

		var other polyLeakToy
		if err := db.Where("name = ?", "cat-keep-other").First(&other).Error; err != nil {
			t.Fatalf("read other type row: %v", err)
		}
		if other.OwnerId != replaceCatID || other.OwnerType != otherTable {
			t.Fatalf("replace changed the other type's row: owner_id=%d owner_type=%q", other.OwnerId, other.OwnerType)
		}
		var dropped polyLeakToy
		if err := db.Where("name = ?", "cat-drop").First(&dropped).Error; err != nil {
			t.Fatalf("read own row: %v", err)
		}
		if dropped.OwnerId == replaceCatID {
			t.Fatalf("replace left the cat model's own child linked: %#v", dropped)
		}
		var created polyLeakToy
		if err := db.Where("name = ?", "cat-replacement").First(&created).Error; err != nil {
			t.Fatalf("read replacement: %v", err)
		}
		if created.OwnerType != catTable || created.OwnerId != replaceCatID {
			t.Fatalf("replacement owner_type=%q owner_id=%d, want the cat model's own table name %q and id %d", created.OwnerType, created.OwnerId, catTable, replaceCatID)
		}
	})
}
