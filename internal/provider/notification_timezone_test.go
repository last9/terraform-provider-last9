package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/last9/terraform-provider-last9/internal/client"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNotificationTimezoneLifecycle(t *testing.T) {
	var zone string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PATCH" {
			var b struct {
				Properties map[string]string `json:"properties"`
				Clear      bool              `json:"alert_notification_timezone_clear_override"`
			}
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				t.Error(err)
			}
			if b.Clear {
				zone = ""
			} else {
				zone = b.Properties["alert_notification_timezone"]
			}
		}
		fmt.Fprintf(w, `{"alert_notification_timezone_supported":true,"properties":{"alert_notification_timezone":%q}}`, zone)
	}))
	defer srv.Close()
	c, err := client.NewClient(&client.Config{APIToken: "token", Org: "example", BaseURL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	res := resourceAlertNotificationTimezone()
	d := schema.TestResourceDataRaw(t, res.Schema, map[string]interface{}{"timezone": "Asia/Kolkata"})
	ctx := context.Background()
	if diags := res.CreateContext(ctx, d, c); diags.HasError() || d.Id() != "example" || zone != "Asia/Kolkata" {
		t.Fatal(diags, d.Id(), zone)
	}
	d.SetId("other")
	if !res.ReadContext(ctx, d, c).HasError() {
		t.Fatal("cross-organization import")
	}
	d.SetId("example")
	if diags := res.DeleteContext(ctx, d, c); diags.HasError() || zone != "" {
		t.Fatal(diags, zone)
	}
}

func TestChannelTimezoneInheritance(t *testing.T) {
	res := resourceNotificationChannel()
	d := schema.TestResourceDataRaw(t, res.Schema, map[string]interface{}{})
	setChannelTimezone(d, &client.NotificationDestination{EffectiveTimezone: "Asia/Kolkata", TimezoneSource: "organization"})
	if d.Get("timezone") != "" || d.Get("effective_timezone") != "Asia/Kolkata" || res.Schema["timezone"].ForceNew {
		t.Fatal("must keep inheritance separate from configuration")
	}
}
