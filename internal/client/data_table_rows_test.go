package client

import (
	"context"
	"testing"
)

func TestRows_MissingRowIsNotFound(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{"data":[],"nextCursor":null}`}, reply{status: 200, body: `[]`})
	if _, err := c.GetRow(context.Background(), "T", 7); !IsNotFound(err) {
		t.Errorf("GetRow = %v, want not found", err)
	}
	if err := c.UpdateRow(context.Background(), "T", 7, map[string]any{"a": nil}); !IsNotFound(err) {
		t.Errorf("UpdateRow = %v, want not found", err)
	}
	const filter = `{"type":"and","filters":[{"columnName":"id","condition":"eq","value":7}]}`
	if got := calls()[0].query.Get("filter"); got != filter {
		t.Errorf("filter = %s, want %s", got, filter)
	}
	if got, want := calls()[1].body, `{"data":{"a":null},"filter":`+filter+`,"returnData":true}`; got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
}
