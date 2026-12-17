package gorm_test

import (
	"os"
	"testing"
)

type inPreloadParent struct {
	ID       string           `gorm:"primary_key" sql:"type:uuid"`
	Children []inPreloadChild `gorm:"foreignkey:ParentID"`
	Tags     []inPreloadTag   `gorm:"many2many:in_preload_parent_tags;"`
}

type inPreloadChild struct {
	ID       int64
	ParentID string          `sql:"type:uuid"`
	Parent   inPreloadParent `gorm:"foreignkey:ParentID"`
}

type inPreloadTag struct {
	ID int64
}

// On postgres, preloading must not need one query parameter per key.
//   - 70000 parents, each with one child and one tag, all keyed by uuid
//   - has many, belongs to and many2many are preloaded across all of them
//
// 70000 is above postgres' limit of 65535 parameters, which an IN list cannot get past.
func TestPreloadMoreKeysThanPostgresParameters(t *testing.T) {
	if os.Getenv("GORM_DIALECT") != "postgres" {
		t.Skip("only relevant for postgres")
	}
	const count = 70000

	mustExec := func(sql string, values ...interface{}) {
		t.Helper()
		if err := DB.Exec(sql, values...).Error; err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, statement := range []string{
		`drop table if exists in_preload_parent_tags, in_preload_children, in_preload_tags, in_preload_parents`,
		`create table in_preload_parents (id uuid primary key)`,
		`create table in_preload_children (id serial primary key, parent_id uuid not null)`,
		`create table in_preload_tags (id serial primary key)`,
		`create table in_preload_parent_tags (in_preload_parent_id uuid not null, in_preload_tag_id int not null)`,
		`insert into in_preload_tags (id) values (1)`,
	} {
		mustExec(statement)
	}
	defer DB.Exec(`drop table if exists in_preload_parent_tags, in_preload_children, in_preload_tags, in_preload_parents`)
	mustExec(`insert into in_preload_parents (id) select gen_random_uuid() from generate_series(1, ?::int)`, count)
	mustExec(`insert into in_preload_children (parent_id) select id from in_preload_parents`)
	mustExec(`insert into in_preload_parent_tags (in_preload_parent_id, in_preload_tag_id) select id, 1 from in_preload_parents`)

	var parents []inPreloadParent
	if err := DB.Preload("Children").Preload("Tags").Find(&parents).Error; err != nil {
		t.Fatal(err)
	}
	if len(parents) != count {
		t.Fatalf("got %d parents, want %d", len(parents), count)
	}
	for _, parent := range parents {
		if len(parent.Children) != 1 || parent.Children[0].ParentID != parent.ID {
			t.Fatalf("parent %s: wrong children %+v", parent.ID, parent.Children)
		}
		if len(parent.Tags) != 1 {
			t.Fatalf("parent %s: got %d tags, want 1", parent.ID, len(parent.Tags))
		}
	}

	var children []inPreloadChild
	if err := DB.Preload("Parent").Find(&children).Error; err != nil {
		t.Fatal(err)
	}
	if len(children) != count {
		t.Fatalf("got %d children, want %d", len(children), count)
	}
	for _, child := range children {
		if child.Parent.ID != child.ParentID {
			t.Fatalf("child %d: parent %q, want %q", child.ID, child.Parent.ID, child.ParentID)
		}
	}
}

type inPreloadUintParent struct {
	ID       uint64               `gorm:"primary_key"`
	Children []inPreloadUintChild `gorm:"foreignkey:ParentID"`
	Tags     []inPreloadUintTag   `gorm:"many2many:in_preload_uint_parent_tags;"`
}

type inPreloadUintChild struct {
	ID       uint64
	ParentID uint64
	Parent   inPreloadUintParent `gorm:"foreignkey:ParentID"`
}

type inPreloadUintTag struct {
	ID uint64
}

// The same as TestPreloadMoreKeysThanPostgresParameters, with unsigned integer keys.
func TestPreloadMoreUintKeysThanPostgresParameters(t *testing.T) {
	if os.Getenv("GORM_DIALECT") != "postgres" {
		t.Skip("only relevant for postgres")
	}
	const count = 70000

	mustExec := func(sql string, values ...interface{}) {
		t.Helper()
		if err := DB.Exec(sql, values...).Error; err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, statement := range []string{
		`drop table if exists in_preload_uint_parent_tags, in_preload_uint_children, in_preload_uint_tags, in_preload_uint_parents`,
		`create table in_preload_uint_parents (id bigint primary key)`,
		`create table in_preload_uint_children (id bigserial primary key, parent_id bigint not null)`,
		`create table in_preload_uint_tags (id bigserial primary key)`,
		`create table in_preload_uint_parent_tags (in_preload_uint_parent_id bigint not null, in_preload_uint_tag_id bigint not null)`,
		`insert into in_preload_uint_tags (id) values (1)`,
	} {
		mustExec(statement)
	}
	defer DB.Exec(`drop table if exists in_preload_uint_parent_tags, in_preload_uint_children, in_preload_uint_tags, in_preload_uint_parents`)
	mustExec(`insert into in_preload_uint_parents (id) select generate_series(1, ?::int)`, count)
	mustExec(`insert into in_preload_uint_children (parent_id) select id from in_preload_uint_parents`)
	mustExec(`insert into in_preload_uint_parent_tags (in_preload_uint_parent_id, in_preload_uint_tag_id) select id, 1 from in_preload_uint_parents`)

	var parents []inPreloadUintParent
	if err := DB.Preload("Children").Preload("Tags").Find(&parents).Error; err != nil {
		t.Fatal(err)
	}
	if len(parents) != count {
		t.Fatalf("got %d parents, want %d", len(parents), count)
	}
	for _, parent := range parents {
		if len(parent.Children) != 1 || parent.Children[0].ParentID != parent.ID {
			t.Fatalf("parent %d: wrong children %+v", parent.ID, parent.Children)
		}
		if len(parent.Tags) != 1 {
			t.Fatalf("parent %d: got %d tags, want 1", parent.ID, len(parent.Tags))
		}
	}

	var children []inPreloadUintChild
	if err := DB.Preload("Parent").Find(&children).Error; err != nil {
		t.Fatal(err)
	}
	if len(children) != count {
		t.Fatalf("got %d children, want %d", len(children), count)
	}
	for _, child := range children {
		if child.Parent.ID != child.ParentID {
			t.Fatalf("child %d: parent %d, want %d", child.ID, child.Parent.ID, child.ParentID)
		}
	}
}
