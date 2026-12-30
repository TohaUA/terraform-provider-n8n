package provider

import (
	"slices"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

type column struct {
	Name string `tfsdk:"name"`
	Type string `tfsdk:"type"`
}

type columnOp int

const (
	deleteColumn columnOp = iota
	addColumn
	moveColumn
)

type columnStep struct {
	Op       columnOp
	ColumnID string
	Name     string
	Type     string
	Index    int
}

// planColumns returns the calls that turn current, sorted by index, into want.
// Columns are matched by name and type, because n8n cannot change a type.
// Deleting first frees the name of a column whose type changes.
func planColumns(current []client.DataTableColumn, want []column) []columnStep {
	var steps []columnStep
	var have []client.DataTableColumn
	for _, c := range current {
		if slices.Contains(want, column{Name: c.Name, Type: c.Type}) {
			have = append(have, c)
			continue
		}
		steps = append(steps, columnStep{Op: deleteColumn, ColumnID: c.ID, Name: c.Name, Type: c.Type})
	}
	for i, w := range want {
		at := slices.IndexFunc(have, func(c client.DataTableColumn) bool { return c.Name == w.Name && c.Type == w.Type })
		switch {
		case at == i:
		case at < 0:
			steps = append(steps, columnStep{Op: addColumn, Name: w.Name, Type: w.Type, Index: i})
			have = slices.Insert(have, i, client.DataTableColumn{Name: w.Name, Type: w.Type})
		default:
			c := have[at]
			steps = append(steps, columnStep{Op: moveColumn, ColumnID: c.ID, Name: c.Name, Type: c.Type, Index: i})
			have = slices.Insert(slices.Delete(have, at, at+1), i, c)
		}
	}
	return steps
}

// droppedColumns names the columns whose data is lost by going from old to
// updated. A renamed column is one of them: n8n sees a new column.
func droppedColumns(old, updated []column) []string {
	var names []string
	for _, c := range old {
		if !slices.Contains(updated, c) {
			names = append(names, c.Name)
		}
	}
	return names
}
