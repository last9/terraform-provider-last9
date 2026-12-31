package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// scheduledSearchNoDataAPI fakes the Last9 API's no-data semantics for log
// rules: the setting lives on the scheduled search's single alert rule, writes
// keep it when on_no_data is absent, "alert" turns it on and "" turns it off,
// and the scheduled-search GET never returns it.
type scheduledSearchNoDataAPI struct {
	t        *testing.T
	stored   map[string]json.RawMessage
	ruleOn   bool
	sent     json.RawMessage
	sentSeen bool
}

func (a *scheduledSearchNoDataAPI) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case (r.Method == http.MethodPost || r.Method == http.MethodPut) && strings.Contains(r.URL.Path, "/logs_settings/scheduled_search"):
		if err := json.NewDecoder(r.Body).Decode(&a.stored); err != nil {
			a.t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		a.sent, a.sentSeen = a.stored["on_no_data"]
		if a.sentSeen {
			var value string
			if err := json.Unmarshal(a.sent, &value); err != nil || (value != "" && value != "alert") {
				a.t.Errorf("API rejects on_no_data %s", a.sent)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			a.ruleOn = value == "alert"
		} else if r.Method == http.MethodPost {
			a.ruleOn = false
		}
		delete(a.stored, "on_no_data")
		a.stored["id"] = json.RawMessage(`"search-1"`)
		a.stored["entity_id"] = json.RawMessage(`"entity-1"`)
		fmt.Fprint(w, mustJSON(a.t, a.stored))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/logs_settings/scheduled_search"):
		fmt.Fprintf(w, "[%s]", mustJSON(a.t, a.stored))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/entities/entity-1/alert-rules"):
		var onNoData any
		if a.ruleOn {
			onNoData = "alert"
		}
		fmt.Fprint(w, mustJSON(a.t, map[string]any{
			"rules": []any{map[string]any{
				"id": "rule-1", "entity_id": "entity-1", "rule_name": json.RawMessage(a.stored["rule_name"]),
				"severity": "breach", "on_no_data": onNoData,
			}},
			"snoozed_until": 0,
		}))
	default:
		a.t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}

func TestScheduledSearchAlertOnNoDataValidation(t *testing.T) {
	field := resourceScheduledSearchAlert().Schema["on_no_data"]
	if field == nil || field.ValidateFunc == nil {
		t.Fatal("on_no_data must have schema validation")
	}
	if warnings, errors := field.ValidateFunc("alert", "on_no_data"); len(warnings) != 0 || len(errors) != 0 {
		t.Fatalf("alert rejected: warnings=%v errors=%v", warnings, errors)
	}
	for _, value := range []string{"ignore", "Alert", ""} {
		if _, errors := field.ValidateFunc(value, "on_no_data"); len(errors) == 0 {
			t.Fatalf("unsupported on_no_data value %q was accepted", value)
		}
	}
}

func TestScheduledSearchAlertOnNoDataLifecycle(t *testing.T) {
	api := &scheduledSearchNoDataAPI{t: t}
	c := reviewClient(t, api.handle)
	r := resourceScheduledSearchAlert()

	config := scheduledSearchResourceConfig("errors", true)
	config["on_no_data"] = "alert"
	state := applyScheduledSearchConfig(t, r, nil, config, c)
	if string(api.sent) != `"alert"` {
		t.Fatalf("create on_no_data = %s, want \"alert\"", api.sent)
	}
	if got := state.Attributes["on_no_data"]; got != "alert" {
		t.Fatalf("read on_no_data after create = %q, want alert", got)
	}
	assertScheduledSearchPlanEmpty(t, r, state, config, c)

	config["name"] = "renamed errors"
	state = applyScheduledSearchConfig(t, r, state, config, c)
	if string(api.sent) != `"alert"` || !api.ruleOn {
		t.Fatalf("unrelated update on_no_data = %s (rule on=%v), want \"alert\" kept on", api.sent, api.ruleOn)
	}

	delete(config, "on_no_data")
	state = applyScheduledSearchConfig(t, r, state, config, c)
	if !api.sentSeen || string(api.sent) != `""` {
		t.Fatalf("removing on_no_data sent %s (present=%v), want explicit \"\" because absence keeps it on", api.sent, api.sentSeen)
	}
	if api.ruleOn {
		t.Fatal("removing on_no_data left the rule's no-data alert on")
	}
	if got := state.Attributes["on_no_data"]; got != "" {
		t.Fatalf("read on_no_data after removal = %q, want empty", got)
	}
	assertScheduledSearchPlanEmpty(t, r, state, config, c)

	// Turned on outside Terraform: refresh must surface it so the plan reverts it.
	api.ruleOn = true
	refreshed, diags := r.RefreshWithoutUpgrade(context.Background(), state, c)
	if diags.HasError() {
		t.Fatal(diags)
	}
	if got := refreshed.Attributes["on_no_data"]; got != "alert" {
		t.Fatalf("refresh on_no_data = %q, want alert from the alert rule", got)
	}
	diff, err := r.Diff(context.Background(), refreshed, terraform.NewResourceConfigRaw(config), c)
	if err != nil {
		t.Fatal(err)
	}
	if diff == nil || diff.Attributes["on_no_data"] == nil {
		t.Fatalf("plan after out-of-band enable should revert on_no_data, got %#v", diff)
	}
}

func TestScheduledSearchAlertOnNoDataOmittedOnCreateWhenUnset(t *testing.T) {
	api := &scheduledSearchNoDataAPI{t: t}
	c := reviewClient(t, api.handle)
	r := resourceScheduledSearchAlert()

	state := applyScheduledSearchConfig(t, r, nil, scheduledSearchResourceConfig("errors", true), c)
	if api.sentSeen {
		t.Fatalf("unset on_no_data sent %s on create, want omitted", api.sent)
	}
	if got := state.Attributes["on_no_data"]; got != "" {
		t.Fatalf("read on_no_data = %q, want empty", got)
	}
}

func assertScheduledSearchPlanEmpty(t *testing.T, r *schema.Resource, state *terraform.InstanceState, config map[string]interface{}, c interface{}) {
	t.Helper()
	diff, err := r.Diff(context.Background(), state, terraform.NewResourceConfigRaw(config), c)
	if err != nil {
		t.Fatal(err)
	}
	if diff != nil && !diff.Empty() {
		t.Fatalf("re-plan should be empty, got %#v", diff.Attributes)
	}
}
