package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/tohaua/terraform-provider-n8n/internal/client"
)

// settingsTest does not run in parallel, because the whole instance shares its
// settings, and puts them back at the end.
func settingsTest(t *testing.T, area client.SettingsArea, steps ...resource.TestStep) {
	t.Helper()
	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			before, err := testAccClient(t).GetSettings(context.Background(), area)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := testAccClient(t).UpdateSettings(context.Background(), area, before); err != nil {
					t.Errorf("the settings were not restored: %v", err)
				}
			})
		},
		ProtoV6ProviderFactories: testAccFactories,
		Steps:                    steps,
	})
}

// changeSettings plays the person who edits the settings in n8n.
func changeSettings(t *testing.T, area client.SettingsArea, key string, value any) func() {
	return func() {
		t.Helper()
		c := testAccClient(t)
		s, err := c.GetSettings(context.Background(), area)
		if err != nil {
			t.Fatal(err)
		}
		s[key] = value
		if _, err := c.UpdateSettings(context.Background(), area, s); err != nil {
			t.Fatal(err)
		}
	}
}

func remoteSetting(t *testing.T, area client.SettingsArea, key, want string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		s, err := testAccClient(t).GetSettings(context.Background(), area)
		if err != nil {
			return err
		}
		if got := fmt.Sprint(s[key]); got != want {
			return fmt.Errorf("%s in n8n = %s, want %s", key, got, want)
		}
		return nil
	}
}

// envManagedServer answers every GET with settings and refuses every PUT like an
// n8n that has environment variables for them.
func envManagedServer(t *testing.T, settings, message string) *client.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			answer(w, http.StatusConflict, map[string]any{"message": message})
			return
		}
		_, _ = io.WriteString(w, settings)
	}))
	t.Cleanup(srv.Close)
	c, err := client.New(client.Config{BaseURL: srv.URL, APIKey: "k"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}
