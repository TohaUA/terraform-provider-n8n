package client

import (
	"context"
	"strings"
	"testing"
)

func TestSettings_KeepsFieldsItDoesNotKnow(t *testing.T) {
	c, calls := fakeAPI(t, reply{status: 200, body: `{"enabled":false,"globalReadLimit":1200,"addedLater":true,"envManagedFields":["enabled"]}`})
	s, err := c.GetSettings(context.Background(), SettingsRateLimits)
	if err != nil {
		t.Fatal(err)
	}
	s["globalReadLimit"] = 5
	if _, err := c.UpdateSettings(context.Background(), SettingsRateLimits, s); err != nil {
		t.Fatal(err)
	}
	put := calls()[1]
	if put.method != "PUT" || put.path != "/api/v1/settings/rate-limits" {
		t.Errorf("request = %s %s", put.method, put.path)
	}
	if want := `"addedLater":true`; !strings.Contains(put.body, want) || !strings.Contains(put.body, `"globalReadLimit":5`) {
		t.Errorf("body = %s, want %s in it", put.body, want)
	}
}
