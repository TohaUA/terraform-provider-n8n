package provider

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// applySteps imitates n8n: adding and moving shift the other columns, and an
// index past the end is refused.
func applySteps(t *testing.T, cols []client.DataTableColumn, steps []columnStep) []client.DataTableColumn {
	t.Helper()
	cols = slices.Clone(cols)
	take := func(id string) client.DataTableColumn {
		i := slices.IndexFunc(cols, func(c client.DataTableColumn) bool { return c.ID == id })
		if i < 0 {
			t.Fatalf("a step names the unknown column %q", id)
		}
		c := cols[i]
		cols = slices.Delete(cols, i, i+1)
		return c
	}
	put := func(c client.DataTableColumn, index int) {
		if index < 0 || index > len(cols) {
			t.Fatalf("index %d is past the end of %d columns", index, len(cols))
		}
		cols = slices.Insert(cols, index, c)
	}
	for _, s := range steps {
		switch s.Op {
		case deleteColumn:
			take(s.ColumnID)
		case moveColumn:
			put(take(s.ColumnID), s.Index)
		case addColumn:
			if slices.ContainsFunc(cols, func(c client.DataTableColumn) bool { return strings.EqualFold(c.Name, s.Name) }) {
				t.Fatalf("column %q is added while it still exists", s.Name)
			}
			put(client.DataTableColumn{ID: "new", Name: s.Name, Type: s.Type}, s.Index)
		default:
			t.Fatalf("unknown step %+v", s)
		}
	}
	return cols
}

func TestPlanColumns(t *testing.T) {
	str := func(names ...string) []column {
		out := []column{}
		for _, n := range names {
			out = append(out, column{Name: n, Type: "string"})
		}
		return out
	}
	for name, tc := range map[string]struct {
		current []column
		want    []column
		result  string
		steps   int
	}{
		"no change":    {str("a", "b", "c"), str("a", "b", "c"), "a:string:a b:string:b c:string:c", 0},
		"append":       {str("a"), str("a", "b"), "a:string:a b:string:new", 1},
		"insert first": {str("a", "b"), str("x", "a", "b"), "x:string:new a:string:a b:string:b", 1},
		"remove":       {str("a", "b", "c"), str("a", "c"), "a:string:a c:string:c", 1},
		"swap two":     {str("a", "b"), str("b", "a"), "b:string:b a:string:a", 1},
		"all at once":  {str("a", "b", "c"), str("c", "x", "a"), "c:string:c x:string:new a:string:a", 3},
		"type change":  {str("a", "b", "c"), []column{{"a", "string"}, {"b", "number"}, {"c", "string"}}, "a:string:a b:number:new c:string:c", 2},
		"case change":  {str("a", "b"), str("a", "B"), "a:string:a B:string:new", 2},
		"empty to two": {str(), str("a", "b"), "a:string:new b:string:new", 2},
		"two to empty": {str("a", "b"), str(), "", 2},
		"reverse of four": {str("a", "b", "c", "d"), str("d", "c", "b", "a"),
			"d:string:d c:string:c b:string:b a:string:a", 3},
	} {
		t.Run(name, func(t *testing.T) {
			var current []client.DataTableColumn
			for i, c := range tc.current {
				current = append(current, client.DataTableColumn{ID: c.Name, Name: c.Name, Type: c.Type, Index: i})
			}
			steps := planColumns(current, tc.want)
			var got []string
			for _, c := range applySteps(t, current, steps) {
				got = append(got, fmt.Sprintf("%s:%s:%s", c.Name, c.Type, c.ID))
			}
			if s := strings.Join(got, " "); s != tc.result {
				t.Errorf("result = %q, want %q", s, tc.result)
			}
			if len(steps) != tc.steps {
				t.Errorf("%d steps %+v, want %d", len(steps), steps, tc.steps)
			}
		})
	}
}

func TestDroppedColumns(t *testing.T) {
	old := []column{{"a", "string"}, {"b", "string"}}
	for name, tc := range map[string]struct {
		updated []column
		want    []string
	}{
		"rename":      {[]column{{"a", "string"}, {"b2", "string"}}, []string{"b"}},
		"type change": {[]column{{"a", "string"}, {"b", "number"}}, []string{"b"}},
		"reorder":     {[]column{{"b", "string"}, {"a", "string"}}, nil},
		"add":         {[]column{{"a", "string"}, {"x", "date"}, {"b", "string"}}, nil},
		"remove all":  {nil, []string{"a", "b"}},
	} {
		if got := droppedColumns(old, tc.updated); !slices.Equal(got, tc.want) {
			t.Errorf("%s: dropped = %q, want %q", name, got, tc.want)
		}
	}
}
