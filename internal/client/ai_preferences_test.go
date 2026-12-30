package client

import (
	"context"
	"testing"
)

func TestAIPreference_Requests(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{"id":"p1","content":"c","scope":"user","userId":"U","projectId":null,"source":"api"}`})
	p, err := c.CreateAIPreference(context.Background(), AIPreference{Content: "c", Scope: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "p1" || p.UserID == nil || *p.UserID != "U" || p.ProjectID != nil {
		t.Errorf("preference = %+v", p)
	}
	if err := c.UpdateAIPreference(context.Background(), "p1", *p); err != nil {
		t.Fatal(err)
	}
	// n8n rejects unknown keys, the ID included.
	for i, want := range []string{
		`{"content":"c","scope":"user","userId":null,"projectId":null}`,
		`{"content":"c","scope":"user","userId":"U","projectId":null}`,
	} {
		if got := calls()[i].body; got != want {
			t.Errorf("body %d = %s\nwant %s", i, got, want)
		}
	}
	if calls()[0].header.Get("Idempotency-Key") == "" {
		t.Error("the create request has no idempotency key")
	}
}

// People can switch preferences off in n8n. They still exist then.
func TestAIPreference_FeatureOffIsNotMissing(t *testing.T) {
	for body, missing := range map[string]bool{
		`{"message":"Not Found"}`:                       false,
		`{"message":"Preference with id p1 not found"}`: true,
	} {
		c, _ := fakeAPI(t, reply{status: 404, body: body})
		_, getErr := c.GetAIPreference(context.Background(), "p1")
		for name, err := range map[string]error{"get": getErr, "delete": c.DeleteAIPreference(context.Background(), "p1")} {
			if err == nil || IsNotFound(err) != missing {
				t.Errorf("%s with %s: err = %v, want missing = %v", name, body, err, missing)
			}
		}
	}
}
