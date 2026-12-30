package client

import (
	"context"
	"testing"
)

func TestUpdateAgent_SendsTheHash(t *testing.T) {
	for hash, want := range map[string]string{
		"h1": `{"baseConfigHash":"h1","config":{"name":"a"}}`,
		"":   `{"baseConfigHash":null,"config":{"name":"a"}}`,
	} {
		c, calls := fakeAPI(t, reply{status: 200, body: `{"id":"A","configHash":"h2"}`})
		got, err := c.UpdateAgent(context.Background(), "A", map[string]any{"name": "a"}, hash)
		if err != nil || got.ConfigHash != "h2" {
			t.Fatalf("got %+v, %v", got, err)
		}
		if body := calls()[0].body; body != want {
			t.Errorf("body = %s, want %s", body, want)
		}
	}
}

func TestCreateAgent_LeavesOutWhatIsNotSet(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 201, body: `{"id":"A"}`})
	if _, err := c.CreateAgent(context.Background(), AgentCreate{Name: "a", Config: map[string]any{"name": "a"}}); err != nil {
		t.Fatal(err)
	}
	if got := calls()[0]; got.body != `{"name":"a","config":{"name":"a"}}` || got.header.Get("Idempotency-Key") == "" {
		t.Errorf("body = %s, Idempotency-Key = %q", got.body, got.header.Get("Idempotency-Key"))
	}
}
