package client

import (
	"context"
	"testing"
)

func TestSkill_RequestBodies(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{"id":"s1","skillHash":"h2","references":[{"path":"a","content":"b"}]}`})
	s, err := c.CreateSkill(context.Background(), Skill{Name: "n", Description: "d", Instructions: "i", Scope: "instance"})
	if err != nil {
		t.Fatal(err)
	}
	if s.ID != "s1" || s.SkillHash != "h2" || len(s.References) != 1 {
		t.Errorf("skill = %+v", s)
	}
	project := "P"
	if _, err := c.UpdateSkill(context.Background(), "s1", Skill{
		Name: "n", Description: "d", Instructions: "i", Scope: "project", ProjectID: &project, SkillHash: "h1",
		References: []SkillReference{{Path: "a", Content: "Yg==", IsBinary: true}},
	}); err != nil {
		t.Fatal(err)
	}
	// n8n rejects unknown keys, and an update needs every field, null included.
	for i, want := range []string{
		`{"name":"n","description":"d","instructions":"i","references":[],"scope":"instance","projectId":null,"availableToAssistant":false,"availableToMCP":false}`,
		`{"name":"n","description":"d","instructions":"i","references":[{"path":"a","content":"Yg==","isBinary":true}],"scope":"project","projectId":"P","availableToAssistant":false,"availableToMCP":false,"skillHash":"h1"}`,
	} {
		if got := calls()[i].body; got != want {
			t.Errorf("body %d = %s\nwant %s", i, got, want)
		}
	}
	if calls()[0].header.Get("Idempotency-Key") == "" {
		t.Error("the create request has no idempotency key")
	}
}

// Taking a feature that is off for a missing object would drop the object from
// the Terraform state.
func TestSkill_FeatureOffIsNotMissing(t *testing.T) {
	for body, missing := range map[string]bool{
		`{"message":"Not Found"}`:       false,
		`{"message":"Skill not found"}`: true,
	} {
		c, _ := fakeAPI(t, reply{status: 404, body: body})
		_, getErr := c.GetSkill(context.Background(), "s1")
		for name, err := range map[string]error{"get": getErr, "delete": c.DeleteSkill(context.Background(), "s1")} {
			if err == nil || IsNotFound(err) != missing {
				t.Errorf("%s with %s: err = %v, want missing = %v", name, body, err, missing)
			}
		}
	}
}
