package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/last9/terraform-provider-last9/internal/client"
)

func validateAlertZone(v interface{}, key string) ([]string, []error) {
	zone := v.(string)
	if zone == "recipient" || zone == "UTC" {
		return nil, nil
	}
	if _, err := time.LoadLocation(zone); err != nil || !strings.Contains(zone, "/") || strings.HasPrefix(zone, "posix/") || strings.HasPrefix(zone, "right/") {
		return nil, []error{fmt.Errorf("%s must be an IANA location or UTC", key)}
	}
	return nil, nil
}

func setChannelTimezone(d *schema.ResourceData, ch *client.NotificationDestination) {
	d.Set("timezone", ch.Timezone)
	d.Set("effective_timezone", ch.EffectiveTimezone)
	d.Set("timezone_source", ch.TimezoneSource)
	d.Set("display_format", ch.DisplayFormat)
}

func resourceAlertNotificationTimezone() *schema.Resource {
	return &schema.Resource{
		CreateContext: writeOrgZone,
		UpdateContext: writeOrgZone,
		ReadContext:   readOrgZone,
		DeleteContext: clearOrgZone,
		Importer:      &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext},
		Schema: map[string]*schema.Schema{
			"timezone": {Type: schema.TypeString, Required: true, Description: "Organization default alert timezone, an IANA location or UTC.", ValidateFunc: func(v interface{}, key string) ([]string, []error) {
				if v == "recipient" {
					return nil, []error{fmt.Errorf("recipient is only supported on Slack channels")}
				}
				return validateAlertZone(v, key)
			}},
		},
	}
}

func currentOrgZone(d *schema.ResourceData, c *client.Client) (string, error) {
	if d.Id() != "" && d.Id() != c.OrganizationSlug() {
		return "", fmt.Errorf("resource ID must match the configured organization slug")
	}
	return c.AlertNotificationTimezone()
}

func readOrgZone(_ context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	zone, err := currentOrgZone(d, m.(*client.Client))
	if err != nil {
		return diag.FromErr(err)
	}
	if zone == "" {
		d.SetId("")
		return nil
	}
	return diag.FromErr(d.Set("timezone", zone))
}

func writeOrgZone(_ context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*client.Client)
	current, err := currentOrgZone(d, c)
	if err != nil {
		return diag.FromErr(err)
	}
	if d.Id() == "" && current != "" {
		return diag.Errorf("import the existing timezone with the organization slug before managing it")
	}
	zone := d.Get("timezone").(string)
	if err := c.Patch("/settings/", map[string]any{"properties": map[string]string{"alert_notification_timezone": zone}}, nil); err != nil {
		return diag.FromErr(err)
	}
	d.SetId(c.OrganizationSlug())
	actual, err := c.AlertNotificationTimezone()
	if err != nil {
		return diag.FromErr(err)
	}
	if actual != zone {
		return diag.Errorf("organization timezone was not confirmed after update")
	}
	return nil
}

func clearOrgZone(_ context.Context, d *schema.ResourceData, m interface{}) diag.Diagnostics {
	c := m.(*client.Client)
	current, err := currentOrgZone(d, c)
	if err != nil {
		return diag.FromErr(err)
	}
	if current == "" {
		return nil
	}
	if current != d.Get("timezone") {
		return diag.Errorf("organization timezone changed, refresh before clearing it")
	}
	if err := c.Patch("/settings/", map[string]bool{"alert_notification_timezone_clear_override": true}, nil); err != nil {
		return diag.FromErr(err)
	}
	actual, err := c.AlertNotificationTimezone()
	if err != nil {
		return diag.FromErr(err)
	}
	if actual != "" {
		return diag.Errorf("organization timezone reset was not confirmed")
	}
	return nil
}
