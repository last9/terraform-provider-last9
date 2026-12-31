---
page_title: "last9_scheduled_search_alert Resource - Last9"
subcategory: ""
description: |-
  Manages a Last9 scheduled search alert for log-based alerting.
---

# last9_scheduled_search_alert (Resource)

Manages a Last9 scheduled search alert. These alerts run log queries on a schedule and trigger when results match threshold conditions.

For more information about scheduled search alerts, see the [Last9 Control Plane documentation](https://last9.io/docs/control-plane/). For notification channel configuration, see [Notification Channels](https://last9.io/docs/notification-channels/).

-> **Note** Scheduled search alerts are region-scoped. Use `last9_notification_destination` data source or `last9_notification_channel` resource to get notification destination IDs.

## Example Usage

### Basic Error Count Alert

```terraform
resource "last9_scheduled_search_alert" "error_count" {
  region           = "ap-south-1"
  name             = "High Error Count Alert"
  query_type       = "logjson-aggregate"
  physical_index   = "logs"
  telemetry        = "logs"
  search_frequency = 300  # 5 minutes

  query = jsonencode([
    {
      type  = "filter"
      query = {
        "$and" = [
          { "$eq" = ["SeverityText", "ERROR"] }
        ]
      }
    }
  ])

  # Merged pipeline executed by the scheduled-search runner (query + post-processor)
  resultant_query = jsonencode([
    {
      type  = "filter"
      query = {
        "$and" = [
          { "$eq" = ["SeverityText", "ERROR"] }
        ]
      }
    },
    {
      type = "aggregate"
      aggregates = [
        {
          function = { "$count" = [] }
          as       = "result"
        }
      ]
      groupby = {}
    }
  ])

  post_processor {
    type = "aggregate"

    aggregates {
      function = jsonencode({ "$count" = [] })
      as       = "error_count"
    }

    groupby = "{}"
  }

  threshold {
    operator = ">"
    value    = 100
  }

  alert_destinations = [last9_notification_channel.slack.id]
}
```

### Alert with Grouping

```terraform
resource "last9_scheduled_search_alert" "errors_by_service" {
  region           = "ap-south-1"
  name             = "Errors by Service"
  query_type       = "logjson-aggregate"
  physical_index   = "logs"
  telemetry        = "logs"
  search_frequency = 600  # 10 minutes

  query = jsonencode([
    {
      type  = "filter"
      query = {
        "$and" = [
          { "$eq" = ["SeverityText", "ERROR"] }
        ]
      }
    }
  ])

  resultant_query = jsonencode([
    {
      type  = "filter"
      query = {
        "$and" = [
          { "$eq" = ["SeverityText", "ERROR"] }
        ]
      }
    },
    {
      type = "aggregate"
      aggregates = [
        {
          function = { "$count" = [] }
          as       = "result"
        }
      ]
      groupby = { "service" = "$attributes.service" }
    }
  ])

  post_processor {
    type = "aggregate"

    aggregates {
      function = jsonencode({ "$count" = [] })
      as       = "error_count"
    }

    groupby = jsonencode({ "service" = "$attributes.service" })
  }

  threshold {
    operator = ">="
    value    = 50
  }

  alert_destinations = [last9_notification_channel.slack.id]
}
```

### No Data Alert

```terraform
resource "last9_scheduled_search_alert" "checkout_logs" {
  # ... query, resultant_query, post_processor, threshold as above ...
  search_frequency = 300
  on_no_data       = "alert"
}
```

With `on_no_data = "alert"`, Last9 raises a distinct **No data** alert after the search has produced no results for twice `search_frequency` (rounded up to whole minutes) plus 2 minutes, e.g. 12 minutes for a 300-second frequency. This also applies to a search that has never matched: the timer starts when the setting is turned on. After results return, the No data alert resolves through the normal cool-off, typically in about 11 minutes.

Use it for searches that should always match, such as a heartbeat or request log. Do not enable it on searches where no matches are normal, like an error-count rule: it would fire whenever nothing goes wrong.

## Schema

### Required

- `region` (String) Region for the alert (e.g., "ap-south-1").
- `name` (String) Name of the scheduled search alert.
- `query` (String) JSON-encoded LogJSON query pipeline.
- `post_processor` (Block) Post-processor configuration. See [Post Processor](#post-processor) below.
- `search_frequency` (Number) Search frequency in seconds (60-86400).
- `threshold` (Block) Threshold configuration. See [Threshold](#threshold) below.
- `alert_destinations` (List of Number) List of notification destination IDs.

### Optional

- `query_type` (String) Query type. Default: `logjson-aggregate`.
- `physical_index` (String) Physical index to search. Default: `logs`.
- `telemetry` (String) Telemetry type. Default: `logs`.
- `resultant_query` (String, Optional+Computed) Full executable aggregate pipeline. Required for aggregate creates and when `query` or `post_processor` changes; omitted configuration preserves the imported value on unrelated edits.
- `on_no_data` (String) Set to `alert` to raise a distinct No data alert after twice `search_frequency` plus 2 minutes without results. Omit to disable it; removing it turns the setting off. See [No Data Alert](#no-data-alert).

### Resultant Query

Supply the full pipeline the scheduled-search runner executes, including filter and aggregate stages. The provider does not compile it from `query` and `post_processor`. It must be a non-empty JSON array of objects, and the aggregate output alias must be `"result"` (the runner reads the `result` metric key).

```terraform
resultant_query = jsonencode([
  # ... filter stages from query ...
  {
    type = "aggregate"
    aggregates = [
      {
        function = { "$count" = [] }
        as       = "result"
      }
    ]
    groupby = {}
  }
])
```

### Read-Only

- `id` (String) The ID of the scheduled search alert.

### Post Processor

The `post_processor` block supports:

- `type` (String, Required) Post-processor type (e.g., "aggregate").
- `aggregates` (Block List, Required) Aggregation functions. See [Aggregates](#aggregates) below.
- `groupby` (String) JSON-encoded grouping specification.

### Aggregates

The `aggregates` block supports:

- `function` (String, Required) JSON-encoded aggregation function (e.g., `{"$count": []}`, `{"$sum": ["field"]}`, `{"$avg": ["field"]}`).
- `as` (String, Required) Output field name for the aggregation result.

### Threshold

The `threshold` block supports:

- `operator` (String, Required) Comparison operator. Valid values: `>`, `<`, `>=`, `<=`, `==`, `!=`.
- `value` (Number, Required) Threshold value.

## Import

Scheduled search alerts can be imported using the format `region:id:name`:

```shell
terraform import last9_scheduled_search_alert.example ap-south-1:abc123:my-alert
```

The name is the remainder after the first two separators, so it may contain colons.
