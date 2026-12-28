package gorm

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestCloneSearch(t *testing.T) {
	s := new(search)
	s.Where("name = ?", "jinzhu").Order("name").Attrs("name", "jinzhu").Select("name, age")

	s1 := s.clone()
	s1.Where("age = ?", 20).Order("age").Attrs("email", "a@e.org").Select("email")

	if reflect.DeepEqual(s.whereConditions, s1.whereConditions) {
		t.Errorf("Where should be copied")
	}

	if reflect.DeepEqual(s.orders, s1.orders) {
		t.Errorf("Order should be copied")
	}

	if reflect.DeepEqual(s.initAttrs, s1.initAttrs) {
		t.Errorf("InitAttrs should be copied")
	}

	if reflect.DeepEqual(s.Select, s1.Select) {
		t.Errorf("selectStr should be copied")
	}
}

func TestCloneSearchCopiesConditionMaps(t *testing.T) {
	s := new(search)
	s.Where([]int{1, 2}).Or([]int{3}).Not([]int{4}).Having([]int{5})

	s1 := s.clone()
	for _, conditions := range [][]map[string]interface{}{s1.whereConditions, s1.orConditions, s1.notConditions, s1.havingConditions} {
		conditions[0]["args"] = []interface{}{"changed"}
	}

	for _, conditions := range [][]map[string]interface{}{s.whereConditions, s.orConditions, s.notConditions, s.havingConditions} {
		if args := conditions[0]["args"].([]interface{}); len(args) != 0 {
			t.Errorf("clone should not share condition maps, got args %v", args)
		}
	}
}

func TestBuildConditionDoesNotModifyClause(t *testing.T) {
	db := &DB{dialect: &sqlite3{}}
	db.parent = db
	scope := db.NewScope(&struct{ ID int }{})
	clause := map[string]interface{}{"query": []int{1, 2}, "args": []interface{}{}}

	if sql := scope.buildCondition(clause, true); !strings.Contains(sql, "IN") {
		t.Errorf("expected an IN condition, got %q", sql)
	}
	if args := clause["args"].([]interface{}); len(args) != 0 {
		t.Errorf("buildCondition should not write args into the clause, got %v", args)
	}
	if len(scope.SQLVars) != 2 {
		t.Errorf("expected 2 bound vars, got %v", scope.SQLVars)
	}
}

func TestWhereCloneCorruption(t *testing.T) {
	for whereCount := 1; whereCount <= 8; whereCount++ {
		t.Run(fmt.Sprintf("w=%d", whereCount), func(t *testing.T) {
			s := new(search)
			for w := 0; w < whereCount; w++ {
				s = s.clone().Where(fmt.Sprintf("w%d = ?", w), fmt.Sprintf("value%d", w))
			}
			if len(s.whereConditions) != whereCount {
				t.Errorf("s: where count should be %d", whereCount)
			}

			q1 := s.clone().Where("finalThing = ?", "THING1")
			q2 := s.clone().Where("finalThing = ?", "THING2")

			if reflect.DeepEqual(q1.whereConditions, q2.whereConditions) {
				t.Errorf("Where conditions should be different")
			}
		})
	}
}
