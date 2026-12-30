package client

import (
	"context"
	"strings"
	"testing"
)

const testInvite = "http://n8n.example.com/signup?token=invite-link-token"

func TestInviteUser(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 201, body: `[{"user":{"id":"u1","email":"a@example.com","inviteAcceptUrl":"` + testInvite + `","emailSent":false,"role":"global:chatUser"},"error":""}]`})
	u, err := c.InviteUser(context.Background(), "a@example.com", "global:chatUser")
	if err != nil {
		t.Fatal(err)
	}
	if want := (User{ID: "u1", Email: "a@example.com", Role: "global:chatUser", IsPending: true}); *u != want {
		t.Errorf("user = %+v, want %+v", *u, want)
	}
	got := calls()[0]
	if got.method != "POST" || got.path != "/api/v1/users" || got.body != `[{"email":"a@example.com","role":"global:chatUser"}]` {
		t.Errorf("request = %s %s %s", got.method, got.path, got.body)
	}
}

func TestInviteUser_Failures(t *testing.T) {
	for name, tc := range map[string]struct {
		reply   reply
		want    string
		created bool
	}{
		"mail failed": {
			reply{status: 201, body: `[{"user":{"id":"u1","email":"a@example.com","role":"global:member"},"error":"mail server refused ` + testInvite + `"}]`},
			"mail server refused", true,
		},
		"mail failed, link in the answer": {
			reply{status: 201, body: `[{"user":{"id":"u1","email":"a@example.com","inviteAcceptUrl":"` + testInvite + `","role":"global:member"},"error":"mail server is down"}]`},
			"mail server is down", true,
		},
		"no user":         {reply{status: 201, body: `[{"error":"nope"}]`}, "nope", false},
		"active user":     {reply{status: 201, body: `[]`}, "already has an account", false},
		"without an ID":   {reply{status: 201, body: `[{"user":{},"error":""}]`}, "no user", false},
		"refused":         {reply{status: 400, body: `{"message":"bad ` + testInvite + `"}`}, "n8n answered 400: bad", false},
		"not JSON at all": {reply{status: 500, body: `oops "` + testInvite + `"`}, "n8n answered 500: oops", false},
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := fakeAPI(t, tc.reply)
			u, err := c.InviteUser(context.Background(), "a@example.com", "global:member")
			if err == nil {
				t.Fatal("want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %q in it", err, tc.want)
			}
			if strings.Contains(err.Error(), "invite-link-token") {
				t.Errorf("the invite link is in the error: %v", err)
			}
			if (u != nil) != tc.created {
				t.Errorf("user = %+v, want one: %v", u, tc.created)
			}
		})
	}
}

func TestGetUser_AsksForTheRole(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{"id":"u1","email":"a+b/c@example.com","isPending":true,"role":"global:member"}`})
	u, err := c.GetUser(context.Background(), "a+b/c@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if u.Role != "global:member" || !u.IsPending {
		t.Errorf("user = %+v", u)
	}
	if got := calls()[0]; got.path != "/api/v1/users/a+b/c@example.com" || got.query.Get("includeRole") != "true" {
		t.Errorf("path = %s, query = %v", got.path, got.query)
	}
}

func TestDeleteUser_SendsTransferID(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 204})
	for _, project := range []string{"", "P1"} {
		if err := c.DeleteUser(context.Background(), "u1", project); err != nil {
			t.Fatal(err)
		}
	}
	if q := calls()[0].query; q.Has("transferId") {
		t.Errorf("query without a project = %v", q)
	}
	if q := calls()[1].query; q.Get("transferId") != "P1" {
		t.Errorf("query = %v", q)
	}
}

// n8n answers 404 for a missing target project too. Taking that for a deleted
// user would drop a living account from the state.
func TestDeleteUser_MissingProjectIsNotAMissingUser(t *testing.T) {
	missing := reply{status: 404, body: `{"message":"the transferee project was not found in DB"}`}
	c, _ := fakeAPI(t, missing, reply{status: 200, body: `{"id":"u1"}`})
	err := c.DeleteUser(context.Background(), "u1", "P1")
	if err == nil || IsNotFound(err) || !strings.Contains(err.Error(), "transferee project") {
		t.Errorf("user exists: err = %v", err)
	}
	c, _ = fakeAPI(t, missing, reply{status: 404})
	if err := c.DeleteUser(context.Background(), "u1", "P1"); !IsNotFound(err) {
		t.Errorf("user is gone: err = %v", err)
	}
}
