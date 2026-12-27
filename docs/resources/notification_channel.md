---
page_title: "last9_notification_channel Resource - Last9"
subcategory: ""
description: |-
  Manages a Last9 notification channel for alert routing.
---

# last9_notification_channel (Resource)

Manages a Last9 notification channel. Notification channels define where alerts are sent.

For more information about setting up notification channels, see the [Notification Channels documentation](https://last9.io/docs/notification-channels/).

## Alert timezone

Set `timezone = "Asia/Kolkata"` to display Indian time, `"UTC"` for UTC or `"recipient"` for Slack viewer time. Omitting the argument inherits the organization alert default. Removing an override updates the channel in place. Teams uses `type = "generic_webhook"` with a recognized Teams URL. Raw webhooks and machine integrations keep their original payloads.

Inspect `effective_timezone`, `timezone_source` and `display_format` to understand the result. An empty effective timezone with source `default` retains existing behavior. An empty source indicates an older API. Upgrade the API before setting a timezone.

## Supported Channel Types

| Type | Description | Destination Format |
|------|-------------|-------------------|
| `slack` (Slack App) | Last9 Slack App, `chat.postMessage` via bot token | Slack channel ID (e.g. `C0123456789`) |
| `slack` (webhook, legacy) | Slack incoming webhook | `https://hooks.slack.com/...` URL |
| `pagerduty` | PagerDuty Events API v2 | Integration key |
| `email` | Email notifications | Email address |
| `generic_webhook` | Custom webhook | Endpoint URL |

~> **Note** Email channels are not supported for SLO alerts. Use Slack, PagerDuty, or webhooks for SLO alerting.

!> **Important** Creating **new** Slack webhook channels is no longer supported by the Last9 API. New Slack channels must use the Slack App (set `slack_app_mode = true`). Existing webhook channels continue to work and can be updated, but mode cannot be switched after creation. To install the Last9 Slack App and obtain a channel ID, visit **Settings → Notifications → Integrations** in the Last9 dashboard.

## Example Usage

### Slack Channel (Slack App)

The Slack App delivers messages via `chat.postMessage` using an OAuth-installed bot token. It unlocks interactive messages, in-place message updates, and multi-channel delivery from a single workspace install. Install the Slack App once per Last9 org from the dashboard, then reference the target channel by its Slack channel ID.

```terraform
resource "last9_notification_channel" "slack_alerts" {
  name           = "Platform Alerts Slack"
  type           = "slack"
  slack_app_mode = true
  destination    = "C0123456789" # Slack channel ID
  send_resolved  = true
  service_owner_handle = "oncall,platform-team"
}
```

### Slack Channel (Webhook, Legacy)

~> **Note** The Last9 API rejects creation of new Slack webhook channels. Use the Slack App example above for new channels. This example is shown only for reference when managing existing webhook channels in state.

```terraform
resource "last9_notification_channel" "slack_alerts_legacy" {
  name          = "Platform Alerts Slack (legacy)"
  type          = "slack"
  destination   = "https://hooks.slack.com/services/T00000000/B00000000/XXXXXXXX"
  send_resolved = true
}
```

### PagerDuty Channel

```terraform
resource "last9_notification_channel" "pagerduty" {
  name          = "Platform PagerDuty"
  type          = "pagerduty"
  destination   = "<integration-key>"
  send_resolved = true
}
```

### Generic Webhook

```terraform
resource "last9_notification_channel" "webhook" {
  name          = "Custom Webhook"
  type          = "generic_webhook"
  destination   = "https://api.example.com/alerts"
  send_resolved = false
}
```

### Generic Webhook with Custom Headers

```terraform
resource "last9_notification_channel" "webhook_with_auth" {
  name          = "Authenticated Webhook"
  type          = "generic_webhook"
  destination   = "https://api.example.com/alerts"
  send_resolved = true

  headers = {
    "Authorization" = "Bearer ${var.webhook_token}"
    "X-Custom-Header" = "my-value"
  }
}
```

### Generic Webhook with a Custom CA

```terraform
resource "last9_notification_channel" "webhook_with_ca" {
  name                   = "Private Webhook"
  type                   = "generic_webhook"
  destination            = "https://alerts.internal.example.com/events"
  webhook_ca_certificate = file("${path.module}/webhook-ca.pem")
}
```

## Schema

### Required

- `name` (String) Name of the notification channel.
- `type` (String) Channel type: `slack`, `pagerduty`, `email`, or `generic_webhook`.
- `destination` (String) Destination URL, key, or email address depending on type.

### Optional

- `send_resolved` (Boolean) Whether to send notifications when alerts are resolved. Default: `true`.
- `headers` (Map of String) Custom HTTP headers to send with webhook requests. Only applicable for `generic_webhook` type. Useful for authentication tokens or custom metadata.
- `webhook_ca_certificate` (String, Sensitive) CA certificate used to verify TLS for a `generic_webhook`. Set to an empty string to clear a configured certificate.
- `slack_app_mode` (Boolean) Only valid for `type = "slack"`. When `true`, deliver via the Last9 Slack App (`chat.postMessage` via OAuth bot token) and treat `destination` as a Slack channel ID. When `false` or unset, deliver via Slack incoming webhook and treat `destination` as a `https://hooks.slack.com/` URL. **Force-new**: mode cannot be changed after the channel is created. New Slack channels must set this to `true`; the API no longer accepts new webhook Slack channels.
- `service_owner_handle` (String) Comma-separated Slack handles or email addresses to mention. Only applicable for `slack` and `email` types.
- `timezone` (String) Alert display timezone override: an IANA location, `UTC`, or `recipient` (Slack only). Omit to inherit the organization default; removing it updates the channel in place.

### Read-Only

- `id` (Number) The ID of the notification channel.
- `global` (Boolean) Whether this is a global (master) channel.
- `in_use` (Boolean) Whether the channel has any attachments.
- `organization_id` (String) Organization ID.
- `created_at` (String) Creation timestamp.
- `updated_at` (String) Last update timestamp.
- `effective_timezone` (String) Resolved alert display timezone, including inheritance; empty keeps the existing behavior.
- `timezone_source` (String) Where `effective_timezone` comes from: `channel`, `organization`, `default` or `unsupported`; empty on older APIs.
- `display_format` (String) Alert display format identified by the API (e.g. distinguishes Teams from a raw webhook).

## Webhook Payload Structure

When using `generic_webhook`, Last9 sends the following JSON payload:

```json
{
  "routing_key": "<webhook-url>",
  "event_action": "trigger",
  "dedup_key": "<unique-key-max-255-chars>",
  "client": "Last9 Dashboard",
  "client_url": "https://app.last9.io/...",
  "payload": {
    "summary": "Alert: High Error Rate on api-service",
    "source": "api-service.prod",
    "severity": "critical",
    "timestamp": "2024-01-15T10:30:00Z",
    "component": "api-service",
    "group": "production",
    "class": "Static Threshold",
    "custom_details": {
      "rule_name": "High Error Rate",
      "telemetry_type": "metrics",
      "query": "sum(rate(http_errors_total[5m]))",
      "evaluation_frequency": "1m",
      "alert_condition": "> 100",
      "metric_name": "http_errors_total"
    }
  },
  "images": [],
  "links": []
}
```

| Field | Description |
|-------|-------------|
| `event_action` | `trigger`, `acknowledge`, or `resolve` |
| `dedup_key` | Correlation key for grouping related events (max 255 chars) |
| `payload.severity` | `critical`, `error`, `warning`, or `info` |
| `payload.timestamp` | ISO 8601 format |

-> **Note** The `send_resolved` option controls whether `resolve` events are sent when alerts clear.

-> **Note** When `headers` are configured, they are included in every HTTP request to the webhook endpoint.

## Import

Notification channels can be imported using the channel ID:

```shell
terraform import last9_notification_channel.example <channel_id>
```
