---
page_title: "last9_alert_notification_timezone Resource - Last9"
description: "Manage the organization default timezone for alert messages."
---

# last9_alert_notification_timezone

An administrator can manage one default per organization. This affects supported human-readable alerts. Existing channel overrides take precedence. Browser dates, reports and mute schedules stay independent.

```hcl
resource "last9_alert_notification_timezone" "default" {
  timezone = "Asia/Kolkata"
}
```

`timezone` is required. Use an IANA location or UTC. Destroy clears this preference and restores the existing channel behavior. Import any pre-existing preference with the organization slug before applying.

```shell
terraform import last9_alert_notification_timezone.default example-org
```
