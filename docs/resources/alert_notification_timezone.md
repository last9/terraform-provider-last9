---
page_title: "last9_alert_notification_timezone Resource - Last9"
subcategory: ""
description: |-
  Manages the organization default timezone for alert messages.
---

# last9_alert_notification_timezone (Resource)

Manages the single organization default timezone for supported human-readable alerts. Channel overrides (`last9_notification_channel.timezone`) take precedence. Browser dates, reports and mute schedules stay independent. Managing it requires an administrator token.

## Example Usage

```terraform
resource "last9_alert_notification_timezone" "default" {
  timezone = "Asia/Kolkata"
}
```

## Schema

### Required

- `timezone` (String) Organization default alert timezone: an IANA location (e.g. `Asia/Kolkata`) or `UTC`. `recipient` is only valid on Slack channels.

### Read-Only

- `id` (String) The organization slug configured on the provider.

Create fails when the organization already has a default; import it first. Destroy clears the default, restoring the previous channel behavior, and fails if the default changed outside Terraform since the last refresh. Older APIs that do not support the setting fail every operation.

## Import

Import an existing default with the provider's organization slug:

```shell
terraform import last9_alert_notification_timezone.default example-org
```
