package client

import (
	"context"
	"testing"
)

func TestGetDataTable_SortsColumns(t *testing.T) {
	c, _ := fakeAPI(t, reply{status: 200, body: `{"id":"T","name":"n","projectId":"P","columns":[
		{"id":"C3","name":"c","type":"date","index":2},
		{"id":"C1","name":"a","type":"string","index":0},
		{"id":"C2","name":"b","type":"number","index":1}]}`})
	got, err := c.GetDataTable(context.Background(), "T")
	if err != nil {
		t.Fatal(err)
	}
	names := ""
	for _, col := range got.Columns {
		names += col.Name
	}
	if names != "abc" || got.ProjectID != "P" {
		t.Errorf("columns = %q in project %q, want \"abc\" in \"P\"", names, got.ProjectID)
	}
}

// n8n refuses a body without columns, although a table may have none.
func TestCreateDataTable_SendsEmptyColumns(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 201, body: `{"id":"T"}`})
	if _, err := c.CreateDataTable(context.Background(), DataTableCreate{Name: "n"}); err != nil {
		t.Fatal(err)
	}
	if got := calls()[0]; got.body != `{"name":"n","columns":[]}` || got.header.Get("Idempotency-Key") == "" {
		t.Errorf("body = %s, Idempotency-Key = %q", got.body, got.header.Get("Idempotency-Key"))
	}
}

func TestRenameDataTable_LostAnswer(t *testing.T) {
	conflict := reply{status: 409, body: `{"message":"Data table with name 'new' already exists in this project"}`}
	c, _ := fakeAPI(t, reply{status: 504}, conflict, reply{status: 200, body: `{"id":"T","name":"new"}`})
	if err := c.RenameDataTable(context.Background(), "T", "new"); err != nil {
		t.Errorf("the rename worked, but got %v", err)
	}
	c, _ = fakeAPI(t, conflict, reply{status: 200, body: `{"id":"T","name":"old"}`})
	if err := c.RenameDataTable(context.Background(), "T", "new"); !IsConflict(err) {
		t.Errorf("err = %v, want the conflict with another table", err)
	}
}
