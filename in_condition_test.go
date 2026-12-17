package gorm

import (
	"math"
	"reflect"
	"testing"

	"github.com/lib/pq"
)

type namedStringKey string

func TestScopeInCondition(t *testing.T) {
	one, two := "one", "two"
	tests := []struct {
		name      string
		dialect   Dialect
		columns   []string
		keys      [][]interface{}
		wantQuery string
		wantArgs  []interface{}
	}{
		{
			name:      "postgres string keys use one array argument",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{"a"}, {"b"}},
			wantQuery: `"id" = ANY (?)`,
			wantArgs:  []interface{}{pq.StringArray{"a", "b"}},
		},
		{
			name:      "postgres named string keys use one array argument",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{namedStringKey("a")}, {namedStringKey("b")}},
			wantQuery: `"id" = ANY (?)`,
			wantArgs:  []interface{}{pq.StringArray{"a", "b"}},
		},
		{
			name:      "postgres integer keys use one array argument",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{1}, {int64(2)}, {uint8(3)}},
			wantQuery: `"id" = ANY (?)`,
			wantArgs:  []interface{}{pq.Int64Array{1, 2, 3}},
		},
		{
			name:      "postgres unsigned integer keys use one array argument",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{uint(1)}, {uint64(2)}, {uint64(math.MaxInt64)}},
			wantQuery: `"id" = ANY (?)`,
			wantArgs:  []interface{}{pq.Int64Array{1, 2, math.MaxInt64}},
		},
		{
			name:      "postgres unsigned keys above the int64 range fall back to IN",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{uint64(1)}, {uint64(math.MaxInt64) + 1}},
			wantQuery: `"id" IN (?,?)`,
			wantArgs:  []interface{}{uint64(1), uint64(math.MaxInt64) + 1},
		},
		{
			name:      "postgres keys of mixed kinds fall back to IN",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{"a"}, {2}},
			wantQuery: `"id" IN (?,?)`,
			wantArgs:  []interface{}{"a", 2},
		},
		{
			name:      "postgres pointer keys fall back to IN",
			dialect:   &postgres{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{&one}, {&two}},
			wantQuery: `"id" IN (?,?)`,
			wantArgs:  []interface{}{&one, &two},
		},
		{
			name:      "postgres composite keys fall back to IN",
			dialect:   &postgres{},
			columns:   []string{"a", "b"},
			keys:      [][]interface{}{{"a1", "b1"}, {"a2", "b2"}},
			wantQuery: `("a","b") IN ((?,?),(?,?))`,
			wantArgs:  []interface{}{"a1", "b1", "a2", "b2"},
		},
		{
			name:      "other dialects keep the IN list",
			dialect:   &sqlite3{},
			columns:   []string{"id"},
			keys:      [][]interface{}{{"a"}, {"b"}},
			wantQuery: `"id" IN (?,?)`,
			wantArgs:  []interface{}{"a", "b"},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			scope := &Scope{db: &DB{dialect: test.dialect}}
			query, args := scope.inCondition(test.columns, test.keys)
			if query != test.wantQuery {
				t.Errorf("query: got %q, want %q", query, test.wantQuery)
			}
			if !reflect.DeepEqual(args, test.wantArgs) {
				t.Errorf("args: got %#v, want %#v", args, test.wantArgs)
			}
		})
	}
}
