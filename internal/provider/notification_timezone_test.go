package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/last9/terraform-provider-last9/internal/client"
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

func TestChannelTimezoneUpdateRequests(t *testing.T) {
	for _, tc := range []struct {
		name, newName, newZone, wantMethod, wantZone string
	}{
		{"name edit keeps override", "renamed", "Asia/Kolkata", http.MethodPut, "Asia/Kolkata"},
		{"timezone-only edit patches", "alerts", "UTC", http.MethodPatch, "UTC"},
		{"override removal patches inherit", "alerts", "", http.MethodPatch, "inherit"},
		{"combined removal puts inherit", "renamed", "", http.MethodPut, "inherit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var method string
			var body map[string]interface{}
			c := reviewClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodPut, http.MethodPatch:
					method = r.Method
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
						t.Error(err)
					}
					fmt.Fprintf(w, `{"id":7,"name":%q,"type":"email","timezone":%q,"timezone_source":"channel"}`, tc.newName, tc.newZone)
				case http.MethodGet:
					fmt.Fprintf(w, `[{"id":7,"name":%q,"type":"email","destination":"a@example.com","send_resolved":true,"timezone":%q,"timezone_source":"channel"}]`, tc.newName, tc.newZone)
				default:
					t.Errorf("unexpected %s %s", r.Method, r.URL)
				}
			})
			res := resourceNotificationChannel()
			state := schema.TestResourceDataRaw(t, res.Schema, map[string]interface{}{
				"name": "alerts", "type": "email", "destination": "a@example.com", "timezone": "Asia/Kolkata",
			})
			state.SetId("7")
			config := map[string]interface{}{"name": tc.newName, "type": "email", "destination": "a@example.com"}
			if tc.newZone != "" {
				config["timezone"] = tc.newZone
			}
			diff, err := res.Diff(context.Background(), state.State(), terraform.NewResourceConfigRaw(config), c)
			if err != nil {
				t.Fatal(err)
			}
			if _, ds := res.Apply(context.Background(), state.State(), diff, c); ds.HasError() {
				t.Fatal(ds)
			}
			if method != tc.wantMethod || body["timezone"] != tc.wantZone {
				t.Fatalf("want %s timezone=%q, got %s %#v", tc.wantMethod, tc.wantZone, method, body)
			}
		})
	}
}
