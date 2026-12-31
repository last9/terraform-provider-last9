package client

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// ErrNotificationChannelNotFound is returned by GetNotificationDestination
// and FindNotificationDestinationByName specifically when the destination
// list was fetched successfully but no row matches — as opposed to the
// lookup itself failing (transport error, non-2xx response, malformed
// JSON). Callers that need to tell "genuinely doesn't exist" apart from "we
// couldn't tell" (e.g. to decide whether a missing channel means it was
// deleted, versus the API being temporarily unavailable) should check for
// this with errors.Is rather than treating any non-nil error the same way.
var ErrNotificationChannelNotFound = errors.New("notification channel not found")

type Config struct {
	// Direct access token (legacy) - for read/write operations
	APIToken string
	// Refresh token for automatic token management
	RefreshToken string
	// Delete token - required for delete operations (separate scope)
	DeleteToken string
	// Refresh token for delete operations (generates access tokens with delete scope)
	DeleteRefreshToken string
	// Organization slug
	Org string
	// API base URL
	BaseURL string
}

type AccessToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	ExpiresAt    int64     `json:"expires_at"`
	IssuedAt     int64     `json:"issued_at"`
	Type         string    `json:"type"`
	Scopes       []string  `json:"scopes"`
	expiresAt    time.Time // Cached parsed time
}

type Client struct {
	config     *Config
	httpClient *http.Client
	// Token management for read/write operations
	tokenMutex  sync.RWMutex
	accessToken *AccessToken
	// Delete token management (separate from access token due to scope requirements)
	deleteToken       string       // Static delete token (legacy)
	deleteAccessToken *AccessToken // Cached delete access token from refresh
	deleteTokenMutex  sync.RWMutex // Mutex for delete token refresh
}

func NewClient(config *Config) (*Client, error) {
	client := &Client{
		config:      config,
		deleteToken: config.DeleteToken,
		httpClient: &http.Client{
			Timeout: 30 * time.Second,
		},
	}

	// If refresh token is provided, fetch initial access token
	if config.RefreshToken != "" {
		token, err := client.refreshAccessToken()
		if err != nil {
			return nil, fmt.Errorf("failed to get initial access token: %w", err)
		}
		client.accessToken = token
	} else if config.APIToken != "" {
		// Use direct access token (legacy mode)
		client.accessToken = &AccessToken{
			AccessToken: config.APIToken,
			expiresAt:   time.Now().Add(24 * time.Hour), // Assume valid for 24h
		}
	} else {
		return nil, fmt.Errorf("either api_token or refresh_token must be provided")
	}

	return client, nil
}

func (c *Client) getAccessToken() (string, error) {
	c.tokenMutex.RLock()
	token := c.accessToken
	c.tokenMutex.RUnlock()

	// Check if token is expired or will expire soon (within 5 minutes)
	if token != nil && time.Now().Before(token.expiresAt.Add(-5*time.Minute)) {
		return token.AccessToken, nil
	}

	// Token expired or missing, refresh it
	if c.config.RefreshToken != "" {
		c.tokenMutex.Lock()
		defer c.tokenMutex.Unlock()

		// Double-check after acquiring lock
		if c.accessToken != nil && time.Now().Before(c.accessToken.expiresAt.Add(-5*time.Minute)) {
			return c.accessToken.AccessToken, nil
		}

		newToken, err := c.refreshAccessToken()
		if err != nil {
			return "", fmt.Errorf("failed to refresh access token: %w", err)
		}
		c.accessToken = newToken
		return newToken.AccessToken, nil
	}

	// Fallback to direct API token
	if c.config.APIToken != "" {
		return c.config.APIToken, nil
	}

	return "", fmt.Errorf("no valid authentication token available")
}

func (c *Client) refreshAccessToken() (*AccessToken, error) {
	reqBody := struct {
		RefreshToken string `json:"refresh_token"`
	}{
		RefreshToken: c.config.RefreshToken,
	}

	reqURL := fmt.Sprintf("%s/api/v4/oauth/access_token", c.config.BaseURL)
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request body: %w", err)
	}

	req, err := http.NewRequest("POST", reqURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API error: %s - %s", resp.Status, string(bodyBytes))
	}

	var token AccessToken
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	// Parse expires_at
	token.expiresAt = time.Unix(token.ExpiresAt, 0)

	return &token, nil
}

// refreshDeleteAccessToken obtains a new access token using the delete refresh token.
// The delete refresh token generates access tokens with delete scope.
func (c *Client) refreshDeleteAccessToken() (*AccessToken, error) {
	reqBody := struct {
		RefreshToken string `json:"refresh_token"`
	}{
		RefreshToken: c.config.DeleteRefreshToken,
	}

	reqURL := fmt.Sprintf("%s/api/v4/oauth/access_token", c.config.BaseURL)
	jsonBody, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request body: %w", err)
	}

	req, err := http.NewRequest("POST", reqURL, bytes.NewBuffer(jsonBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("API error: %s - %s", resp.Status, string(bodyBytes))
	}

	var token AccessToken
	if err := json.NewDecoder(resp.Body).Decode(&token); err != nil {
		return nil, fmt.Errorf("failed to decode response: %w", err)
	}

	// Parse expires_at
	token.expiresAt = time.Unix(token.ExpiresAt, 0)

	return &token, nil
}

// getDeleteAccessToken returns a valid delete access token, refreshing if necessary.
// Falls back to static delete token if no delete refresh token is configured.
func (c *Client) getDeleteAccessToken() (string, error) {
	// If delete refresh token is configured, use dynamic token management
	if c.config.DeleteRefreshToken != "" {
		c.deleteTokenMutex.RLock()
		token := c.deleteAccessToken
		c.deleteTokenMutex.RUnlock()

		// Check if token is valid and not expiring soon
		if token != nil && time.Now().Before(token.expiresAt.Add(-5*time.Minute)) {
			return token.AccessToken, nil
		}

		// Token expired or missing, refresh it
		c.deleteTokenMutex.Lock()
		defer c.deleteTokenMutex.Unlock()

		// Double-check after acquiring lock
		if c.deleteAccessToken != nil && time.Now().Before(c.deleteAccessToken.expiresAt.Add(-5*time.Minute)) {
			return c.deleteAccessToken.AccessToken, nil
		}

		newToken, err := c.refreshDeleteAccessToken()
		if err != nil {
			return "", fmt.Errorf("failed to refresh delete access token: %w", err)
		}
		c.deleteAccessToken = newToken
		return newToken.AccessToken, nil
	}

	// Fall back to static delete token (legacy mode)
	if c.deleteToken != "" {
		return c.deleteToken, nil
	}

	return "", fmt.Errorf("delete_token or delete_refresh_token is required for delete operations")
}

func (c *Client) doRequest(method, path string, body interface{}) (*http.Response, error) {
	return c.doRequestWithHeaders(method, path, body, nil)
}

func (c *Client) doRequestWithHeaders(method, path string, body interface{}, headers map[string]string) (*http.Response, error) {
	// Get valid access token
	accessToken, err := c.getAccessToken()
	if err != nil {
		return nil, err
	}

	var reqBody io.Reader
	var jsonBodyBytes []byte
	if body != nil {
		jsonBodyBytes, err = json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal request body: %w", err)
		}
		reqBody = bytes.NewBuffer(jsonBodyBytes)
	}

	reqURL := fmt.Sprintf("%s/api/v4/organizations/%s%s", c.config.BaseURL, c.config.Org, path)

	// Debug logging when TF_LOG is set
	if os.Getenv("TF_LOG") != "" {
		log.Printf("[DEBUG] Last9 API Request: %s %s", method, reqURL)
		if jsonBodyBytes != nil {
			log.Printf("[DEBUG] Last9 API Request Body: %s", redactSensitiveJSON(jsonBodyBytes))
		}
	}

	req, err := http.NewRequest(method, reqURL, reqBody)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	// Use X-LAST9-API-TOKEN header with Bearer prefix as per Last9 API docs
	req.Header.Set("X-LAST9-API-TOKEN", fmt.Sprintf("Bearer %s", accessToken))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to execute request: %w", err)
	}

	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		bodyBytes, _ := io.ReadAll(resp.Body)
		if os.Getenv("TF_LOG") != "" {
			log.Printf("[DEBUG] Last9 API Response Error: %s - %s", resp.Status, string(bodyBytes))
		}
		return nil, fmt.Errorf("API error: %s - %s", resp.Status, string(bodyBytes))
	}

	return resp, nil
}

// decodeResponse reads and decodes the response body with debug logging support.
// It reads the entire body for debugging, logs it if TF_LOG is set, and then unmarshals it.
func (c *Client) decodeResponse(resp *http.Response, result interface{}) error {
	if result == nil {
		return nil
	}

	// Read the response body for debugging
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("failed to read response body: %w", err)
	}

	// Debug logging when TF_LOG is set
	if os.Getenv("TF_LOG") != "" {
		log.Printf("[DEBUG] Last9 API Response Body: %s", redactSensitiveJSON(bodyBytes))
	}

	// Decode the response
	if err := json.Unmarshal(bodyBytes, result); err != nil {
		return fmt.Errorf("failed to decode response: %w", err)
	}

	return nil
}

// redactSensitiveJSON returns a copy of JSON bytes safe for debug logs.
// Known secret keys (AWS credentials, tokens, passwords) are replaced with "***".
func redactSensitiveJSON(raw []byte) string {
	var v interface{}
	if err := json.Unmarshal(raw, &v); err != nil {
		return "[unredactable body]"
	}
	redactSensitiveValue(v)
	out, err := json.Marshal(v)
	if err != nil {
		return "[unredactable body]"
	}
	return string(out)
}

func redactSensitiveValue(v interface{}) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, child := range t {
			if isSensitiveJSONKey(k) {
				t[k] = "***"
				continue
			}
			redactSensitiveValue(child)
		}
	case []interface{}:
		for _, child := range t {
			redactSensitiveValue(child)
		}
	}
}

func isSensitiveJSONKey(key string) bool {
	switch strings.ToLower(key) {
	case "aws_secret_key", "aws_access_key", "password", "secret", "token",
		"access_token", "refresh_token", "api_token", "delete_token",
		"authorization", "x-last9-api-token":
		return true
	default:
		return false
	}
}

func (c *Client) Get(path string, result interface{}) error {
	resp, err := c.doRequest("GET", path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return c.decodeResponse(resp, result)
}

func (c *Client) Post(path string, body interface{}, result interface{}) error {
	resp, err := c.doRequest("POST", path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return c.decodeResponse(resp, result)
}

func (c *Client) Put(path string, body interface{}, result interface{}) error {
	resp, err := c.doRequest("PUT", path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return c.decodeResponse(resp, result)
}

func (c *Client) Patch(path string, body interface{}, result interface{}) error {
	resp, err := c.doRequest("PATCH", path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	return c.decodeResponse(resp, result)
}

func (c *Client) Delete(path string) error {
	return c.DeleteWithHeaders(path, nil)
}

func (c *Client) DeleteWithHeaders(path string, headers map[string]string) error {
	// Get valid delete access token (handles refresh token or static token)
	deleteToken, err := c.getDeleteAccessToken()
	if err != nil {
		return err
	}

	reqURL := fmt.Sprintf("%s/api/v4/organizations/%s%s", c.config.BaseURL, c.config.Org, path)
	req, err := http.NewRequest("DELETE", reqURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Use delete token for delete operations
	req.Header.Set("X-LAST9-API-TOKEN", fmt.Sprintf("Bearer %s", deleteToken))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API error: %s - %s", resp.Status, string(bodyBytes))
	}

	return nil
}

func (c *Client) GetWithHeaders(path string, result interface{}, headers map[string]string) error {
	resp, err := c.doRequestWithHeaders("GET", path, nil, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return c.decodeResponse(resp, result)
}

func (c *Client) PostWithHeaders(path string, body interface{}, result interface{}, headers map[string]string) error {
	resp, err := c.doRequestWithHeaders("POST", path, body, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return c.decodeResponse(resp, result)
}

func (c *Client) PutWithHeaders(path string, body interface{}, result interface{}, headers map[string]string) error {
	resp, err := c.doRequestWithHeaders("PUT", path, body, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return c.decodeResponse(resp, result)
}

// Alert methods
func (c *Client) GetAlert(entityID, alertID string) (*Alert, error) {
	var alert Alert
	err := c.Get(fmt.Sprintf("/entities/%s/alert-rules/%s", entityID, alertID), &alert)
	return &alert, err
}

// ListAlerts returns every alert rule of an entity.
func (c *Client) ListAlerts(entityID string) ([]Alert, error) {
	var result struct {
		Rules []Alert `json:"rules"`
	}
	err := c.Get(fmt.Sprintf("/entities/%s/alert-rules", entityID), &result)
	return result.Rules, err
}

func (c *Client) CreateAlert(entityID string, alert *AlertCreateRequest) (*Alert, error) {
	var result Alert
	err := c.Post(fmt.Sprintf("/entities/%s/alert-rules", entityID), alert, &result)
	return &result, err
}

func (c *Client) UpdateAlert(entityID, alertID string, alert *AlertUpdateRequest) (*Alert, error) {
	var result Alert
	err := c.Put(fmt.Sprintf("/entities/%s/alert-rules/%s", entityID, alertID), alert, &result)
	return &result, err
}

func (c *Client) DeleteAlert(entityID, alertID string) error {
	return c.Delete(fmt.Sprintf("/entities/%s/alert-rules/%s", entityID, alertID))
}

// Macro methods
func (c *Client) GetMacro(clusterID string) (*Macro, error) {
	var macro Macro
	err := c.Get(fmt.Sprintf("/clusters/%s/macros", clusterID), &macro)
	return &macro, err
}

func (c *Client) UpsertMacro(clusterID string, macro *MacroUpsertRequest) (*Macro, error) {
	var result Macro
	err := c.Post(fmt.Sprintf("/clusters/%s/macros", clusterID), macro, &result)
	return &result, err
}

func (c *Client) DeleteMacro(clusterID string) error {
	return c.Delete(fmt.Sprintf("/clusters/%s/macros", clusterID))
}

// Cluster represents a Last9 cluster
type Cluster struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Region    string `json:"region"`
	IsDefault bool   `json:"default"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
}

// ClustersResponse wraps the API response for clusters
type ClustersResponse struct {
	Data   []Cluster `json:"data"`
	Status string    `json:"status"`
}

// GetClusters fetches all clusters for a region
func (c *Client) GetClusters(region string) ([]Cluster, error) {
	var response ClustersResponse
	err := c.Get(fmt.Sprintf("/clusters?region=%s", region), &response)
	if err != nil {
		return nil, err
	}
	return response.Data, nil
}

// GetDefaultCluster returns the default cluster for a region.
// If no default is found, returns the first cluster.
// Returns an error if no clusters exist.
func (c *Client) GetDefaultCluster(region string) (*Cluster, error) {
	clusters, err := c.GetClusters(region)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch clusters: %w", err)
	}

	if len(clusters) == 0 {
		return nil, fmt.Errorf("no clusters found in region %s", region)
	}

	// Find the default cluster
	for i := range clusters {
		if clusters[i].IsDefault {
			return &clusters[i], nil
		}
	}

	// If no default is marked, return the first cluster
	return &clusters[0], nil
}

// Types
type AlertExpressionArg struct {
	ID string `json:"id"`
}

type Alert struct {
	ID                           string                 `json:"id"`
	Name                         string                 `json:"rule_name"`
	Description                  string                 `json:"description"`
	EntityID                     string                 `json:"entity_id"`
	Indicator                    string                 `json:"primary_indicator"`
	Expression                   string                 `json:"expression,omitempty"`
	Condition                    string                 `json:"condition,omitempty"`
	EvalWindow                   int                    `json:"eval_window,omitempty"`
	AlertCondition               string                 `json:"alert_condition,omitempty"`
	Severity                     string                 `json:"severity"`
	MuteUntil                    int                    `json:"mute_until"`
	IsDisabled                   bool                   `json:"is_disabled"`
	Properties                   AlertProperties        `json:"properties"`
	GroupTimeseriesNotifications bool                   `json:"group_timeseries_notifications"`
	OnNoData                     *string                `json:"on_no_data"`
	NotificationChannels         []string               `json:"notification_channels,omitempty"`
	RecurringMuteSchedule        *RecurringMuteSchedule `json:"recurring_mute_schedule,omitempty"`

	ExpressionArgs map[string]*AlertExpressionArg `json:"expression_args,omitempty"`
}

// RecurringMuteWindow is one weekly wall-clock interval during which an alert
// is muted.
type RecurringMuteWindow struct {
	Weekdays  []string `json:"weekdays"`
	StartTime string   `json:"start_time"`
	EndTime   string   `json:"end_time"`
}

type RecurringMuteSchedule struct {
	Enabled  bool                  `json:"enabled"`
	Timezone string                `json:"timezone"`
	Windows  []RecurringMuteWindow `json:"windows"`
}

// RecurringMuteSchedulePatch keeps the three API request states distinct:
// nil field omits the key, a nil Schedule serializes as null, and a schedule
// serializes as an object.
type RecurringMuteSchedulePatch struct {
	Schedule *RecurringMuteSchedule
}

func (p RecurringMuteSchedulePatch) MarshalJSON() ([]byte, error) {
	if p.Schedule == nil {
		return []byte("null"), nil
	}
	return json.Marshal(p.Schedule)
}

type AlertProperties struct {
	Description string                 `json:"description"`
	Runbook     map[string]interface{} `json:"runbook,omitempty"`
	Annotations map[string]string      `json:"annotations,omitempty"`
}

type AlertCreateRequest struct {
	RuleName                     string                      `json:"rule_name"`
	PrimaryIndicator             string                      `json:"primary_indicator"`
	Expression                   string                      `json:"expression,omitempty"`
	Condition                    string                      `json:"condition,omitempty"`
	EvalWindow                   int                         `json:"eval_window,omitempty"`
	AlertCondition               string                      `json:"alert_condition,omitempty"`
	Severity                     string                      `json:"severity"`
	IsDisabled                   bool                        `json:"is_disabled"`
	Properties                   AlertProperties             `json:"properties"`
	GroupTimeseriesNotifications bool                        `json:"group_timeseries_notifications"`
	OnNoData                     *string                     `json:"on_no_data,omitempty"`
	MuteUntil                    int                         `json:"mute_until"`
	ExpressionArgs               map[string]interface{}      `json:"expression_args"`
	NotificationChannels         []string                    `json:"notification_channels,omitempty"`
	RecurringMuteSchedule        *RecurringMuteSchedulePatch `json:"recurring_mute_schedule,omitempty"`
}

type AlertUpdateRequest struct {
	RuleName                     *string                     `json:"rule_name,omitempty"`
	PrimaryIndicator             *string                     `json:"primary_indicator,omitempty"`
	Expression                   *string                     `json:"expression,omitempty"`
	Condition                    *string                     `json:"condition,omitempty"`
	EvalWindow                   *int                        `json:"eval_window,omitempty"`
	AlertCondition               *string                     `json:"alert_condition,omitempty"`
	Severity                     *string                     `json:"severity,omitempty"`
	IsDisabled                   *bool                       `json:"is_disabled,omitempty"`
	Properties                   *AlertProperties            `json:"properties,omitempty"`
	GroupTimeseriesNotifications *bool                       `json:"group_timeseries_notifications,omitempty"`
	OnNoData                     *string                     `json:"on_no_data,omitempty"`
	MuteUntil                    *int                        `json:"mute_until,omitempty"`
	ExpressionArgs               map[string]interface{}      `json:"expression_args,omitempty"`
	NotificationChannels         []string                    `json:"notification_channels,omitempty"`
	RecurringMuteSchedule        *RecurringMuteSchedulePatch `json:"recurring_mute_schedule,omitempty"`
}

type Macro struct {
	ID        string `json:"id"`
	ClusterID string `json:"cluster_id"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type MacroUpsertRequest struct {
	Body string `json:"body"`
}

// Control Plane methods
func (c *Client) GetDropRules(region string) (*DropRulesResponse, error) {
	var result DropRulesResponse
	err := c.Get(fmt.Sprintf("/logs_settings/routing?region=%s", region), &result)
	return &result, err
}

func (c *Client) UpsertDropRule(region string, rule *DropRule) (*DropRulesResponse, error) {
	var result DropRulesResponse
	err := c.Put(fmt.Sprintf("/logs_settings/routing?region=%s", region), rule, &result)
	return &result, err
}

func (c *Client) CreateDropRules(region string, rules *DropRulesRequest) (*DropRulesResponse, error) {
	var result DropRulesResponse
	err := c.Post(fmt.Sprintf("/logs_settings/routing?region=%s", region), rules, &result)
	return &result, err
}

func (c *Client) UpdateDropRules(region, clusterID string, rules *DropRulesRequest) (*DropRulesResponse, error) {
	var result DropRulesResponse
	err := c.Post(fmt.Sprintf("/logs_settings/routing?region=%s&cluster_id=%s", region, clusterID), rules, &result)
	return &result, err
}

func (c *Client) GetForwardRules(region string) (*ForwardRulesResponse, error) {
	var result ForwardRulesResponse
	err := c.Get(fmt.Sprintf("/logs_settings/forward?region=%s", region), &result)
	return &result, err
}

func (c *Client) UpsertForwardRules(region string, rules *ForwardRulesRequest) (*ForwardRulesResponse, error) {
	var result ForwardRulesResponse
	err := c.Post(fmt.Sprintf("/logs_settings/forward?region=%s", region), rules, &result)
	return &result, err
}

func (c *Client) UpdateForwardRules(region, clusterID string, rules *ForwardRulesRequest) (*ForwardRulesResponse, error) {
	var result ForwardRulesResponse
	err := c.Post(fmt.Sprintf("/logs_settings/forward?region=%s&cluster_id=%s", region, clusterID), rules, &result)
	return &result, err
}

func (c *Client) GetRehydration(region string) (*RehydrationResponse, error) {
	var result RehydrationResponse
	err := c.Get(fmt.Sprintf("/logs_settings/rehydration?region=%s", region), &result)
	return &result, err
}

func (c *Client) UpsertRehydration(region string, rehydration *RehydrationRequest) (*RehydrationResponse, error) {
	var result RehydrationResponse
	err := c.Post(fmt.Sprintf("/logs_settings/rehydration?region=%s", region), rehydration, &result)
	return &result, err
}

func (c *Client) UpdateRehydrationStatus(region string, status *RehydrationStatusRequest) error {
	return c.Put(fmt.Sprintf("/logs_settings/rehydration/status?region=%s", region), status, nil)
}

func (c *Client) GetPartitionConfigs(region string) (*PartitionConfigResponse, error) {
	var result PartitionConfigResponse
	err := c.Get(fmt.Sprintf("/logs_settings/physical_indexes?region=%s", region), &result)
	return &result, err
}

func (c *Client) UpsertPartitionConfigs(region string, configs *PartitionConfigRequest) (*PartitionConfigResponse, error) {
	var result PartitionConfigResponse
	err := c.Post(fmt.Sprintf("/logs_settings/physical_indexes?region=%s", region), configs, &result)
	return &result, err
}

// Control Plane Types
type DropRule struct {
	Name      string          `json:"name"`
	Telemetry string          `json:"telemetry"`
	Filters   []RoutingFilter `json:"filters"`
	Action    RoutingAction   `json:"action"`
}

type RoutingFilter struct {
	Key         string  `json:"key"`
	Value       string  `json:"value"`
	Operator    string  `json:"operator"`
	Conjunction *string `json:"conjunction,omitempty"`
}

type RoutingAction struct {
	Name        string            `json:"name"`
	Destination string            `json:"destination"`
	Properties  map[string]string `json:"properties"`
}

type DropRulesRequest struct {
	Properties []DropRule `json:"properties"`
}

type DropRulesResponse struct {
	ID         string     `json:"id"`
	Region     string     `json:"region"`
	Properties []DropRule `json:"properties"`
	CreatedAt  int64      `json:"created_at"`
	UpdatedAt  int64      `json:"updated_at"`
}

type ForwardRule struct {
	Name        string          `json:"name"`
	Telemetry   string          `json:"telemetry"`
	Filters     []RoutingFilter `json:"filters"`
	Destination string          `json:"destination"`
}

type ForwardRulesRequest struct {
	Properties []ForwardRule `json:"properties"`
}

type ForwardRulesResponse struct {
	ID         string        `json:"id"`
	Region     string        `json:"region"`
	Properties []ForwardRule `json:"properties"`
	CreatedAt  int64         `json:"created_at"`
	UpdatedAt  int64         `json:"updated_at"`
}

type RehydrationBlock struct {
	ID                    string          `json:"id"`
	BlockName             string          `json:"block_name"`
	BucketName            *string         `json:"bucket_name,omitempty"`
	PhysicalIndex         string          `json:"physical_index"`
	Telemetry             string          `json:"telemetry"`
	Filters               []RoutingFilter `json:"filters"`
	NotificationChannelID *int64          `json:"notification_channel_id,omitempty"`
	From                  int64           `json:"from"`
	To                    int64           `json:"to"`
	Status                string          `json:"status"`
	Message               string          `json:"message"`
	Granularity           string          `json:"granularity"`
	Targets               []string        `json:"targets"`
}

type RehydrationRequest struct {
	Properties []RehydrationBlock `json:"properties"`
}

type RehydrationResponse struct {
	ID         string             `json:"id"`
	Region     string             `json:"region"`
	Properties []RehydrationBlock `json:"properties"`
	CreatedAt  int64              `json:"created_at"`
	UpdatedAt  int64              `json:"updated_at"`
}

type RehydrationStatusRequest struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Region    string `json:"region"`
	BlockName string `json:"block_name"`
	Message   string `json:"message"`
}

type PartitionConfig struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Telemetry       string          `json:"telemetry"`
	Filters         []RoutingFilter `json:"filters"`
	Destination     string          `json:"destination"`
	BucketName      *string         `json:"bucket_name,omitempty"`
	RetentionPeriod *int            `json:"retention_period,omitempty"`
	Retain          bool            `json:"retain"`
	Status          string          `json:"status"`
}

type PartitionConfigRequest struct {
	Properties []PartitionConfig `json:"properties"`
}

type PartitionConfigResponse struct {
	ID         string            `json:"id"`
	Region     string            `json:"region"`
	Properties []PartitionConfig `json:"properties"`
	CreatedAt  int64             `json:"created_at"`
	UpdatedAt  int64             `json:"updated_at"`
}

// Notification Destination Types
type NotificationDestination struct {
	ID             int                    `json:"id"`
	OrganizationID string                 `json:"organization_id"`
	Name           string                 `json:"name"`
	Destination    string                 `json:"destination"`
	Namespace      string                 `json:"namespace"`
	Service        string                 `json:"service"`
	Type           string                 `json:"type"` // email, slack, pagerduty, webhook, etc.
	SnoozeUntil    int64                  `json:"snooze_until"`
	Global         bool                   `json:"global"`
	Priority       int                    `json:"priority"`
	Property       map[string]interface{} `json:"property"`
	InUse          bool                   `json:"in_use"`
	Usage          map[string]int         `json:"usage"`
	ServiceFqid    string                 `json:"service_fqid"`
	Severity       string                 `json:"severity"`
	CreatedAt      string                 `json:"created_at"`
	UpdatedAt      string                 `json:"updated_at"`
	Services       []string               `json:"services"`
	SendResolved   bool                   `json:"send_resolved"`
}

// NotificationDestinationsResponse is kept for backward compatibility but the API returns an array directly

// Scheduled Search Alert Types
type ScheduledSearchAlert struct {
	RuleName      string                    `json:"rule_name"`
	QueryType     string                    `json:"query_type"`
	PhysicalIndex string                    `json:"physical_index"`
	RuleType      string                    `json:"rule_type"`
	Properties    ScheduledSearchProperties `json:"properties"`
	// OnNoData is "alert" to turn the No data alert on and "" to turn it off;
	// nil leaves the rule's current setting unchanged.
	OnNoData *string `json:"on_no_data,omitempty"`
}

type ScheduledSearchProperties struct {
	Telemetry         string                    `json:"telemetry"`
	Query             string                    `json:"query"` // JSON encoded pipeline
	SavedSearchID     string                    `json:"saved_search_id,omitempty"`
	PostProcessor     []PostProcessor           `json:"post_processor"`
	ResultantQuery    string                    `json:"resultant_query,omitempty"` // Full executable aggregate pipeline sent to the scheduled-search runner
	SearchFrequency   int                       `json:"search_frequency"`
	AlertDestinations []NotificationDestination `json:"alert_destinations"`
	MetricName        string                    `json:"metric_name,omitempty"`
	Threshold         Threshold                 `json:"threshold"`
}

type PostProcessor struct {
	Type       string                 `json:"type"`
	Aggregates []Aggregate            `json:"aggregates"`
	Groupby    map[string]interface{} `json:"groupby"`
}

type Aggregate struct {
	Function map[string]interface{} `json:"function"`
	As       string                 `json:"as"`
}

type Threshold struct {
	Value    float64 `json:"value"`
	Operator string  `json:"operator"` // >, <, >=, <=, ==, !=
}

type ScheduledSearchRequest struct {
	Properties []ScheduledSearchAlert `json:"properties"`
}

// ScheduledSearchAlertFull represents the full alert object returned by the API
type ScheduledSearchAlertFull struct {
	ID             string                    `json:"id"`
	RuleName       string                    `json:"rule_name"`
	EntityID       string                    `json:"entity_id"`
	RuleType       string                    `json:"rule_type"`
	QueryType      string                    `json:"query_type"`
	PhysicalIndex  string                    `json:"physical_index"`
	Region         string                    `json:"region"`
	OrganizationID string                    `json:"organization_id"`
	Properties     ScheduledSearchProperties `json:"properties"`
	CreatedBy      string                    `json:"created_by"`
	CreatedAt      int64                     `json:"created_at"`
	UpdatedAt      int64                     `json:"updated_at"`
}

// ToScheduledSearchAlert converts the full API response to the request format
func (f *ScheduledSearchAlertFull) ToScheduledSearchAlert() ScheduledSearchAlert {
	return ScheduledSearchAlert{
		RuleName:      f.RuleName,
		QueryType:     f.QueryType,
		PhysicalIndex: f.PhysicalIndex,
		RuleType:      f.RuleType,
		Properties:    f.Properties,
	}
}

// ScheduledSearchAlertRule returns the alert rule a scheduled search alerts
// through. The scheduled-search API creates exactly one rule on the search's
// entity and keeps settings such as on_no_data there, not in the search.
func (c *Client) ScheduledSearchAlertRule(alert *ScheduledSearchAlertFull) (*Alert, error) {
	rules, err := c.ListAlerts(alert.EntityID)
	if err != nil {
		return nil, err
	}
	if len(rules) == 0 {
		return nil, fmt.Errorf("scheduled search %q has no alert rule on entity %s", alert.RuleName, alert.EntityID)
	}
	return &rules[0], nil
}

// Notification Destination methods
func (c *Client) ListNotificationDestinations() ([]NotificationDestination, error) {
	var result []NotificationDestination
	err := c.Get("/notification_settings", &result)
	return result, err
}

func (c *Client) GetNotificationDestination(id int) (*NotificationDestination, error) {
	destinations, err := c.ListNotificationDestinations()
	if err != nil {
		return nil, err
	}

	// Find destination by ID
	for _, dest := range destinations {
		if dest.ID == id {
			return &dest, nil
		}
	}

	return nil, fmt.Errorf("%w: id %d", ErrNotificationChannelNotFound, id)
}

// FindNotificationDestinationByName looks up a channel by its display name.
// GET /notification_settings returns both master channel rows (ServiceFqid
// empty) and per-entity binding rows (ServiceFqid set to the bound entity)
// in one flat list, and a binding row's ID is the binding's own row ID, NOT
// the master channel ID that attach/detach expect. A channel that already
// has a live binding somewhere in the org therefore has multiple rows
// sharing its name — matching whichever appears first would risk returning
// a binding row and resolving to the wrong ID (e.g. calling attach on a
// binding-row ID that no /attach route recognizes). Prefer a master row
// (empty ServiceFqid); fall back to any match only if no master row is
// found, so a channel is still resolvable rather than erroring outright.
func (c *Client) FindNotificationDestinationByName(name string) (*NotificationDestination, error) {
	destinations, err := c.ListNotificationDestinations()
	if err != nil {
		return nil, fmt.Errorf("failed to list notification destinations: %w", err)
	}

	var fallback *NotificationDestination
	for i, dest := range destinations {
		if dest.Name != name {
			continue
		}
		if dest.ServiceFqid == "" {
			return &destinations[i], nil
		}
		if fallback == nil {
			fallback = &destinations[i]
		}
	}
	if fallback != nil {
		return fallback, nil
	}

	return nil, fmt.Errorf("%w: %q", ErrNotificationChannelNotFound, name)
}

// AttachNotificationSettingsRequest is the body for binding a channel to an entity.
// Severity is mandatory when EntityID is set (the API returns 400 otherwise).
type AttachNotificationSettingsRequest struct {
	EntityID string `json:"entity_id"`
	Severity string `json:"severity"`
}

// AttachNotificationSettings binds an existing notification channel (by its
// numeric ID) to an entity for the given severity. This is the ONLY thing
// that creates a live notification binding — setting notification_channels
// in an alert-rule create/update request body is a no-op server-side; the
// alert-rules API has no such field, so it's silently dropped.
func (c *Client) AttachNotificationSettings(channelID int, entityID, severity string) (*NotificationDestination, error) {
	var result NotificationDestination
	req := &AttachNotificationSettingsRequest{
		EntityID: entityID,
		Severity: severity,
	}
	err := c.Post(fmt.Sprintf("/notification_settings/%d/attach", channelID), req, &result)
	return &result, err
}

// DetachNotificationSettings removes one binding row (the per-entity child
// record created by an earlier AttachNotificationSettings call — NOT the
// master channel definition). rowID is that row's own id, e.g. from
// GetEntityNotificationBindings, not the channel's master ID used to attach.
//
// Requires the delete-scoped token: DELETE /notification_settings/{id}/attach
// is gated server-side on authorization.RequirePermission(ResourceNotificationSetting,
// Delete) (last9/last9 api/routes_v4.go), and the write scope's permission
// table has no Delete entry for that resource (api/authorization/tables.go).
// A write-scoped token 403s here regardless of entity ownership.
func (c *Client) DetachNotificationSettings(rowID int) error {
	return c.Delete(fmt.Sprintf("/notification_settings/%d/attach", rowID))
}

// GetEntityNotificationBindings returns the live notification-settings rows
// bound to a specific entity, i.e. the ground truth for what will actually
// notify when this entity's alerts fire — as opposed to what a Terraform
// alert resource's notification_channels field claims, which the API does
// not use.
//
// The unfiltered GET /notification_settings (what ListNotificationDestinations
// calls) does NOT include per-entity bound rows in production — verified
// directly against a live tenant: it returned only the org's master/global
// channel definitions (all with an empty service_fqid), even for an entity
// with a real, confirmed-live binding. The bound row only appeared when
// querying with an explicit entity_id filter. So this must hit
// /notification_settings?entity_id=<id> directly rather than filtering
// client-side over the unfiltered list — the earlier version compiled and
// passed every unit test (whose fake server was hand-built to the assumed,
// not the real, API shape) while silently never finding any binding on a
// real tenant, which made every entity look like it had zero notification
// channels regardless of what was actually attached.
func (c *Client) GetEntityNotificationBindings(entityID string) ([]NotificationDestination, error) {
	var destinations []NotificationDestination
	err := c.Get(fmt.Sprintf("/notification_settings?entity_id=%s", url.QueryEscape(entityID)), &destinations)
	if err != nil {
		return nil, fmt.Errorf("failed to list notification destinations for entity %s: %w", entityID, err)
	}

	bindings := make([]NotificationDestination, 0)
	for _, dest := range destinations {
		if dest.ServiceFqid == entityID {
			bindings = append(bindings, dest)
		}
	}
	return bindings, nil
}

// Scheduled Search methods
//
// GetScheduledSearchAlerts lists alerting scheduled searches. It is the
// rule_type=scheduled_search variant of GetScheduledSearchRules (the list
// endpoint defaults to that rule_type when none is given).
func (c *Client) GetScheduledSearchAlerts(region string) ([]ScheduledSearchAlertFull, error) {
	var result []ScheduledSearchAlertFull
	err := c.Get(fmt.Sprintf("/logs_settings/scheduled_search?region=%s", region), &result)
	return result, err
}

// GetScheduledSearchRules lists scheduled search rules of a specific rule_type.
// The list endpoint defaults to rule_type=scheduled_search, so metric-only
// rules (rule_type=streaming_aggregation) must be requested explicitly.
func (c *Client) GetScheduledSearchRules(region, ruleType string) ([]ScheduledSearchAlertFull, error) {
	var result []ScheduledSearchAlertFull
	err := c.Get(fmt.Sprintf("/logs_settings/scheduled_search?region=%s&rule_type=%s", region, ruleType), &result)
	return result, err
}

func (c *Client) CreateScheduledSearchAlert(region string, alert *ScheduledSearchAlert) (*ScheduledSearchAlertFull, error) {
	// The scheduled search API expects a single alert object, not an array
	// Each POST creates a new alert
	var result ScheduledSearchAlertFull
	err := c.Post(fmt.Sprintf("/logs_settings/scheduled_search?region=%s", region), alert, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) UpdateScheduledSearchAlert(region, alertID string, alert *ScheduledSearchAlert) (*ScheduledSearchAlertFull, error) {
	// The scheduled search API expects a single alert object for PUT updates
	var result ScheduledSearchAlertFull
	err := c.Put(fmt.Sprintf("/logs_settings/scheduled_search/%s?region=%s", alertID, region), alert, &result)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *Client) DeleteScheduledSearchAlert(region, alertID string) error {
	// Delete individual scheduled search alert by ID
	return c.Delete(fmt.Sprintf("/logs_settings/scheduled_search/%s?region=%s", alertID, region))
}

// Entity Types

// EntityMetadata contains metadata fields returned nested in the API response
type EntityMetadata struct {
	ID                      string            `json:"id,omitempty"`
	EntityID                string            `json:"entity_id,omitempty"`
	Team                    string            `json:"team,omitempty"`
	Tags                    []string          `json:"tags,omitempty"`
	Labels                  map[string]string `json:"labels,omitempty"`
	Links                   []EntityLink      `json:"links,omitempty"`
	AdhocFilter             *AdhocFilter      `json:"adhoc_filter,omitempty"`
	RenotifyEnabled         *bool             `json:"renotify_enabled,omitempty"`
	RenotifyIntervalSeconds *int              `json:"renotify_interval_seconds,omitempty"`
	RenotifyOccurrences     *int              `json:"renotify_occurrences,omitempty"`
}

type Entity struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	ExternalRef  string            `json:"external_ref"`
	Description  string            `json:"description"`
	DataSource   string            `json:"data_source,omitempty"`
	DataSourceID string            `json:"data_source_id,omitempty"`
	Namespace    string            `json:"namespace,omitempty"`
	Team         string            `json:"team,omitempty"`
	Tier         string            `json:"tier,omitempty"`
	Workspace    string            `json:"workspace,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	EntityClass  string            `json:"entity_class,omitempty"`
	UIReadonly   bool              `json:"ui_readonly"`
	AdhocFilter  *AdhocFilter      `json:"adhoc_filter,omitempty"`
	Indicators   []Indicator       `json:"indicators,omitempty"`
	Links        []EntityLink      `json:"links,omitempty"`
	CreatedAt    int64             `json:"created_at,omitempty"`
	UpdatedAt    int64             `json:"updated_at,omitempty"`
	// Metadata is returned nested in GET response - we extract fields from it
	Metadata *EntityMetadata `json:"metadata,omitempty"`
}

type AdhocFilter struct {
	DataSource string            `json:"data_source"`
	Labels     map[string]string `json:"labels"`
}

type Indicator struct {
	Name  string `json:"name"`
	Query string `json:"query"`
	Unit  string `json:"unit,omitempty"`
}

type EntityLink struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type EntityCreateRequest struct {
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	ExternalRef  string            `json:"external_ref"`
	Description  string            `json:"description,omitempty"`
	DataSource   string            `json:"data_source,omitempty"`
	DataSourceID string            `json:"data_source_id,omitempty"`
	Namespace    string            `json:"namespace,omitempty"`
	Team         string            `json:"team,omitempty"`
	Tier         string            `json:"tier,omitempty"`
	Workspace    string            `json:"workspace,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	EntityClass  string            `json:"entity_class,omitempty"`
	UIReadonly   bool              `json:"ui_readonly"`
	AdhocFilter  *AdhocFilter      `json:"adhoc_filter,omitempty"`
	Indicators   []Indicator       `json:"indicators,omitempty"`
	Links        []EntityLink      `json:"links,omitempty"`
}

type EntityUpdateRequest struct {
	Name         *string           `json:"name,omitempty"`
	Type         *string           `json:"type,omitempty"`
	ExternalRef  *string           `json:"external_ref,omitempty"`
	Description  *string           `json:"description,omitempty"`
	DataSource   *string           `json:"data_source,omitempty"`
	DataSourceID *string           `json:"data_source_id,omitempty"`
	Namespace    *string           `json:"namespace,omitempty"`
	Team         *string           `json:"team,omitempty"`
	Tier         *string           `json:"tier,omitempty"`
	Workspace    *string           `json:"workspace,omitempty"`
	Tags         []string          `json:"tags,omitempty"`
	Labels       map[string]string `json:"labels,omitempty"`
	EntityClass  *string           `json:"entity_class,omitempty"`
	UIReadonly   *bool             `json:"ui_readonly,omitempty"`
	AdhocFilter  *AdhocFilter      `json:"adhoc_filter,omitempty"`
	Indicators   []Indicator       `json:"indicators,omitempty"`
	Links        []EntityLink      `json:"links,omitempty"`
}

type EntitiesListResponse struct {
	Entities []Entity `json:"entities"`
}

// Entity methods
func (c *Client) GetEntity(id string) (*Entity, error) {
	var entity Entity
	err := c.Get(fmt.Sprintf("/entities/%s", id), &entity)
	return &entity, err
}

func (c *Client) GetEntityByExternalRef(externalRef string) (*Entity, error) {
	var response EntitiesListResponse
	err := c.Get(fmt.Sprintf("/entities?external_ref=%s", externalRef), &response)
	if err != nil {
		return nil, err
	}
	if len(response.Entities) == 0 {
		return nil, fmt.Errorf("entity with external_ref '%s' not found", externalRef)
	}
	return &response.Entities[0], nil
}

func (c *Client) ListEntities() (*EntitiesListResponse, error) {
	var response EntitiesListResponse
	err := c.Get("/entities", &response)
	return &response, err
}

func (c *Client) CreateEntity(entity *EntityCreateRequest) (*Entity, error) {
	var result Entity
	err := c.Post("/entities", entity, &result)
	return &result, err
}

func (c *Client) UpdateEntity(id string, entity *EntityUpdateRequest) (*Entity, error) {
	var result Entity
	err := c.Put(fmt.Sprintf("/entities/%s", id), entity, &result)
	return &result, err
}

func (c *Client) DeleteEntity(id string) error {
	return c.Delete(fmt.Sprintf("/entities/%s", id))
}

// EntityMetadataUpdateRequest for updating entity metadata (tags, labels, team, links)
// This is a separate API endpoint from entity update
type EntityMetadataUpdateRequest struct {
	Team                    string            `json:"team"`
	Tags                    []string          `json:"tags,omitempty"`
	Labels                  map[string]string `json:"labels,omitempty"`
	Links                   []EntityLink      `json:"links,omitempty"`
	AdhocFilter             *AdhocFilter      `json:"adhoc_filter,omitempty"`
	RenotifyEnabled         *bool             `json:"renotify_enabled,omitempty"`
	RenotifyIntervalSeconds *int              `json:"renotify_interval_seconds,omitempty"`
	RenotifyOccurrences     *int              `json:"renotify_occurrences,omitempty"`
	// RenotifyClearOverride nulls all three renotify columns, restoring inherited tenant/system defaults.
	RenotifyClearOverride bool `json:"renotify_clear_override,omitempty"`
}

func (c *Client) UpdateEntityMetadata(entityID string, metadata *EntityMetadataUpdateRequest) error {
	var result map[string]interface{}
	return c.Put(fmt.Sprintf("/entities/%s/metadata", entityID), metadata, &result)
}

// KPI Types
type KPI struct {
	ID             string        `json:"id"`
	Name           string        `json:"name"`
	Definition     KPIDefinition `json:"definition"`
	KPIType        string        `json:"kpi_type"`
	OrganizationID string        `json:"organization_id"`
	EntityID       string        `json:"entity_id"`
	CreatedAt      int64         `json:"created_at"`
	UpdatedAt      int64         `json:"updated_at"`
}

type KPIDefinition struct {
	Query  string `json:"query"`
	Source string `json:"source"`
	Unit   string `json:"unit"`
}

type KPICreateRequest struct {
	Name       string        `json:"name"`
	Definition KPIDefinition `json:"definition"`
	KPIType    string        `json:"kpi_type"`
}

type KPIUpdateRequest struct {
	Name       string        `json:"name"`
	Definition KPIDefinition `json:"definition"`
	KPIType    string        `json:"kpi_type"`
}

// NotificationChannel CRUD methods

// NotificationSettingProperty contains optional properties for notification channels
type NotificationSettingProperty struct {
	// ServiceOwnerHandle contains comma-separated Slack handles or email addresses.
	// A non-nil empty value clears a previously configured handle list.
	ServiceOwnerHandle *string `json:"service_owner_handle,omitempty"`
	// WebhookHeaders holds custom headers to be sent with webhook requests (only for generic_webhook type)
	WebhookHeaders map[string]string `json:"webhook_headers,omitempty"`
	// WebhookCACertificate is the optional CA certificate used to verify generic webhook TLS.
	// A non-nil empty value clears a previously configured certificate.
	WebhookCACertificate *string `json:"webhook_ca_certificate,omitempty"`
	// SlackAppMode marks a Slack channel as delivered via the Slack App (bot token + chat.postMessage)
	// instead of incoming webhooks. When true, destination must be a Slack channel ID (e.g. C0123456789).
	SlackAppMode bool `json:"slack_app_mode,omitempty"`
}

// NotificationChannelRequest represents the request body for creating/updating a notification channel
type NotificationChannelRequest struct {
	Name         string                       `json:"name"`
	Type         string                       `json:"type"`
	Destination  string                       `json:"destination"`
	SendResolved bool                         `json:"send_resolved"`
	Property     *NotificationSettingProperty `json:"property,omitempty"`
}

// CreateNotificationDestination creates a new notification channel (master channel)
func (c *Client) CreateNotificationDestination(req *NotificationChannelRequest) (*NotificationDestination, error) {
	var result NotificationDestination
	err := c.Post("/notification_settings", req, &result)
	return &result, err
}

// UpdateNotificationDestination updates an existing notification channel
func (c *Client) UpdateNotificationDestination(id int, req *NotificationChannelRequest) (*NotificationDestination, error) {
	var result NotificationDestination
	err := c.Put(fmt.Sprintf("/notification_settings/%d", id), req, &result)
	return &result, err
}

// DeleteNotificationDestination deletes a notification channel
// Note: This uses a different endpoint format than other operations:
// /api/organizations/{org}/workspace/{org}/notification_settings/{id} (no /v4 prefix)
func (c *Client) DeleteNotificationDestination(id int) error {
	// Get valid delete access token
	deleteToken, err := c.getDeleteAccessToken()
	if err != nil {
		return err
	}

	// Use the workspace-based endpoint (no /v4 prefix)
	reqURL := fmt.Sprintf("%s/api/organizations/%s/workspace/%s/notification_settings/%d",
		c.config.BaseURL, c.config.Org, c.config.Org, id)

	req, err := http.NewRequest("DELETE", reqURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create request: %w", err)
	}

	// Use X-LAST9-API-TOKEN header with delete token
	req.Header.Set("X-LAST9-API-TOKEN", fmt.Sprintf("Bearer %s", deleteToken))
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to execute request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("API error: %s - %s", resp.Status, string(bodyBytes))
	}

	return nil
}

// NotificationChannelAttachRequest represents the request body for attaching a channel to an entity
type NotificationChannelAttachRequest struct {
	EntityID string `json:"entity_id"`
	Severity string `json:"severity"`
}

// NotificationAttachment represents an attachment record (child channel linked to entity)
type NotificationAttachment struct {
	ID        int    `json:"id"`
	ChannelID int    `json:"channel_id"`
	EntityID  string `json:"entity_id"`
	Severity  string `json:"severity"`
}

// AttachNotificationChannel attaches a notification channel to an entity with a severity level
func (c *Client) AttachNotificationChannel(channelID int, req *NotificationChannelAttachRequest) (*NotificationDestination, error) {
	var result NotificationDestination
	err := c.Post(fmt.Sprintf("/notification_settings/%d/attach", channelID), req, &result)
	return &result, err
}

// DetachNotificationChannel detaches a notification channel from an entity
// The API uses DELETE with entity_id as a query parameter
func (c *Client) DetachNotificationChannel(channelID int, entityID string) error {
	return c.Delete(fmt.Sprintf("/notification_settings/%d/attach?entity_id=%s", channelID, entityID))
}

// KPI methods
func (c *Client) CreateKPI(entityID string, req *KPICreateRequest) (*KPI, error) {
	var result KPI
	err := c.Post(fmt.Sprintf("/entities/%s/kpis", entityID), req, &result)
	return &result, err
}

func (c *Client) GetKPI(entityID, kpiID string) (*KPI, error) {
	var result KPI
	err := c.Get(fmt.Sprintf("/entities/%s/kpis/%s", entityID, kpiID), &result)
	return &result, err
}

func (c *Client) UpdateKPI(entityID, kpiID string, req *KPIUpdateRequest) (*KPI, error) {
	var result KPI
	err := c.Put(fmt.Sprintf("/entities/%s/kpis/%s", entityID, kpiID), req, &result)
	return &result, err
}

func (c *Client) DeleteKPI(entityID, kpiID string) error {
	return c.Delete(fmt.Sprintf("/entities/%s/kpis/%s", entityID, kpiID))
}

// Remapping Rule types

type RemappingLogsExtractPrecondition struct {
	Key      string `json:"key"`
	Value    string `json:"value"`
	Operator string `json:"operator"` // equals, not_equals, like
}

type RemappingLogsExtractProperties struct {
	Type             *string                             `json:"type"`
	Preconditions    []*RemappingLogsExtractPrecondition `json:"preconditions,omitempty"`
	RemapKeys        []string                            `json:"remap_keys"`
	TargetAttributes string                              `json:"target_attribute"`
	Action           *string                             `json:"action"`
	Prefix           *string                             `json:"prefix,omitempty"`
}

type RemappingLogsExtractRequest struct {
	Name       string                         `json:"name"`
	Properties RemappingLogsExtractProperties `json:"properties"`
}

type RemappingLogsExtractResponse struct {
	ID         string                         `json:"id"`
	Name       string                         `json:"name"`
	Properties RemappingLogsExtractProperties `json:"properties"`
	CreatedAt  int64                          `json:"created_at"`
	CreatedBy  string                         `json:"created_by"`
	UpdatedAt  *int64                         `json:"updated_at,omitempty"`
	Status     string                         `json:"status"`
}

type RemappingMapProperties struct {
	RemapKeys        []string `json:"remap_keys"`
	TargetAttributes string   `json:"target_attribute"`
}

type RemappingLogsMapRequest struct {
	Name       string                 `json:"name"`
	Properties RemappingMapProperties `json:"properties"`
}

type RemappingLogsMapResponse struct {
	ID         string                 `json:"id"`
	Name       string                 `json:"name"`
	Properties RemappingMapProperties `json:"properties"`
	CreatedAt  int64                  `json:"created_at"`
	CreatedBy  string                 `json:"created_by"`
	UpdatedAt  *int64                 `json:"updated_at,omitempty"`
	Status     string                 `json:"status"`
}

type RemappingTracesMapRequest = RemappingLogsMapRequest
type RemappingTracesMapResponse = RemappingLogsMapResponse

// Remapping Rule methods

func (c *Client) CreateRemappingLogsExtract(region string, req *RemappingLogsExtractRequest) (*RemappingLogsExtractResponse, error) {
	var result RemappingLogsExtractResponse
	err := c.Post(fmt.Sprintf("/otel_settings/remapping/logs_extract?region=%s", region), req, &result)
	return &result, err
}

func (c *Client) GetRemappingLogsExtract(id, region string) (*RemappingLogsExtractResponse, error) {
	var result RemappingLogsExtractResponse
	err := c.Get(fmt.Sprintf("/otel_settings/remapping/logs_extract/%s?region=%s", id, region), &result)
	return &result, err
}

func (c *Client) UpdateRemappingLogsExtract(id, region string, req *RemappingLogsExtractRequest) (*RemappingLogsExtractResponse, error) {
	var result RemappingLogsExtractResponse
	err := c.Put(fmt.Sprintf("/otel_settings/remapping/logs_extract/%s?region=%s", id, region), req, &result)
	return &result, err
}

func (c *Client) DeleteRemappingLogsExtract(id, region string) error {
	return c.Delete(fmt.Sprintf("/otel_settings/remapping/logs_extract/%s?region=%s", id, region))
}

func (c *Client) CreateRemappingLogsMap(region string, req *RemappingLogsMapRequest) (*RemappingLogsMapResponse, error) {
	var result RemappingLogsMapResponse
	err := c.Post(fmt.Sprintf("/otel_settings/remapping/logs_map?region=%s", region), req, &result)
	return &result, err
}

func (c *Client) GetRemappingLogsMap(id, region string) (*RemappingLogsMapResponse, error) {
	var result RemappingLogsMapResponse
	err := c.Get(fmt.Sprintf("/otel_settings/remapping/logs_map/%s?region=%s", id, region), &result)
	return &result, err
}

func (c *Client) UpdateRemappingLogsMap(id, region string, req *RemappingLogsMapRequest) (*RemappingLogsMapResponse, error) {
	var result RemappingLogsMapResponse
	err := c.Put(fmt.Sprintf("/otel_settings/remapping/logs_map/%s?region=%s", id, region), req, &result)
	return &result, err
}

func (c *Client) DeleteRemappingLogsMap(id, region string) error {
	return c.Delete(fmt.Sprintf("/otel_settings/remapping/logs_map/%s?region=%s", id, region))
}

func (c *Client) CreateRemappingTracesMap(region string, req *RemappingTracesMapRequest) (*RemappingTracesMapResponse, error) {
	var result RemappingTracesMapResponse
	err := c.Post(fmt.Sprintf("/otel_settings/remapping/traces_map?region=%s", region), req, &result)
	return &result, err
}

func (c *Client) GetRemappingTracesMap(id, region string) (*RemappingTracesMapResponse, error) {
	var result RemappingTracesMapResponse
	err := c.Get(fmt.Sprintf("/otel_settings/remapping/traces_map/%s?region=%s", id, region), &result)
	return &result, err
}

func (c *Client) UpdateRemappingTracesMap(id, region string, req *RemappingTracesMapRequest) (*RemappingTracesMapResponse, error) {
	var result RemappingTracesMapResponse
	err := c.Put(fmt.Sprintf("/otel_settings/remapping/traces_map/%s?region=%s", id, region), req, &result)
	return &result, err
}

func (c *Client) DeleteRemappingTracesMap(id, region string) error {
	return c.Delete(fmt.Sprintf("/otel_settings/remapping/traces_map/%s?region=%s", id, region))
}

// Dashboard types and methods

type Dashboard struct {
	Links     json.RawMessage      `json:"links,omitempty"`
	Panels    []*DashboardPanel    `json:"panels"`
	Variables []*DashboardVariable `json:"variables"`
	Time      *DashboardTime       `json:"time,omitempty"`
	ID        string               `json:"id,omitempty"`
	Name      string               `json:"name"`
	CreatedBy string               `json:"created_by,omitempty"`
	CreatedAt int64                `json:"created_at,omitempty"`
	UpdatedAt int64                `json:"updated_at,omitempty"`
	Readonly  bool                 `json:"readonly,omitempty"`
}

type DashboardTime struct {
	From         *int64 `json:"from,omitempty"`
	To           *int64 `json:"to,omitempty"`
	RelativeTime *int64 `json:"relative_time,omitempty"`
}

type DashboardPanel struct {
	Collapsed        bool                          `json:"collapsed"`
	FieldOverrides   json.RawMessage               `json:"field_overrides,omitempty"`
	Transformations  json.RawMessage               `json:"transformations,omitempty"`
	Links            json.RawMessage               `json:"links,omitempty"`
	DataLinks        json.RawMessage               `json:"data_links,omitempty"`
	Visualization    *DashboardPanelVisualization  `json:"visualization"`
	PopulatedQueries []*DashboardPanelQueryDetails `json:"queries"`
	Layout           map[string]any                `json:"layout"`
	Version          int                           `json:"version,omitempty"`
	Name             string                        `json:"name"`
	DatasourceID     string                        `json:"datasource_id"`
	Telemetry        string                        `json:"telemetry,omitempty"`
	ID               string                        `json:"id,omitempty"`
	Unit             string                        `json:"unit"`
	CreatedAt        int64                         `json:"created_at,omitempty"`
	UpdatedAt        int64                         `json:"updated_at,omitempty"`
}

type DashboardPanelVisualization struct {
	ValueMappings    json.RawMessage            `json:"value_mappings,omitempty"`
	LogsConfig       json.RawMessage            `json:"logs_config,omitempty"`
	Type             string                     `json:"type"`
	FullWidth        bool                       `json:"full_width"`
	TableConfig      interface{}                `json:"table_config,omitempty"`
	TimeseriesConfig *DashboardTimeseriesConfig `json:"timeseries_config,omitempty"`
	BarConfig        *DashboardBarConfig        `json:"bar_config,omitempty"`
	StatConfig       *DashboardStatConfig       `json:"stat_config,omitempty"`
	MarkdownConfig   *DashboardMarkdownConfig   `json:"markdown_config,omitempty"`
}

type DashboardTimeseriesConfig struct {
	DisplayType string `json:"display_type"`
}

type DashboardBarConfig struct {
	Orientation string `json:"orientation"`
	Stacked     *bool  `json:"stacked,omitempty"`
}

type DashboardStatConfig struct {
	Thresholds []DashboardStatThreshold `json:"thresholds,omitempty"`
}

type DashboardStatThreshold struct {
	Value float64 `json:"value"`
	Color string  `json:"color"`
}

type DashboardMarkdownConfig struct {
	Content string `json:"content"`
}

type DashboardPanelQueryDetails struct {
	Expr            string                    `json:"expr,omitempty"`
	Unit            string                    `json:"unit"`
	Type            string                    `json:"type"`
	Name            string                    `json:"name"`
	Telemetry       string                    `json:"telemetry,omitempty"`
	QueryType       string                    `json:"query_type,omitempty"`
	Legend          DashboardPanelLegend      `json:"legend"`
	LegendPlacement string                    `json:"legend_placement,omitempty"`
	LegendSort      *DashboardPanelLegendSort `json:"legend_sort,omitempty"`
	Matrix          interface{}               `json:"matrix,omitempty"`
}

type DashboardPanelLegend struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

type DashboardPanelLegendSort struct {
	Field     string `json:"field"`
	Direction string `json:"direction"`
}

type DashboardVariable struct {
	Regex         string        `json:"regex,omitempty"`
	IncludeAll    bool          `json:"include_all"`
	AllValue      string        `json:"all_value,omitempty"`
	Values        []interface{} `json:"values"`
	Matches       []string      `json:"matches,omitempty"`
	DisplayName   string        `json:"display_name"`
	Target        string        `json:"target"`
	Type          string        `json:"type"`
	Source        string        `json:"source,omitempty"`
	Multiple      bool          `json:"multiple"`
	Internal      bool          `json:"internal"`
	CurrentValues []any         `json:"current_values"`
}

type DashboardMetadata struct {
	Category string   `json:"_category"`
	Type     string   `json:"_type"`
	Tags     []string `json:"tags"`
}

type DashboardRequest struct {
	Dashboard *Dashboard         `json:"dashboard"`
	Metadata  *DashboardMetadata `json:"metadata"`
}

type DashboardResponse struct {
	Dashboard *Dashboard         `json:"dashboard"`
	Metadata  *DashboardMetadata `json:"metadata"`
}

func (c *Client) CreateDashboard(req *DashboardRequest) (*DashboardResponse, error) {
	var result DashboardResponse
	err := c.Post("/dashboards/", req, &result)
	return &result, err
}

func (c *Client) GetDashboard(id, region string) (*DashboardResponse, error) {
	var result DashboardResponse
	err := c.Get(fmt.Sprintf("/dashboards/%s?region=%s", id, region), &result)
	return &result, err
}

func (c *Client) UpdateDashboard(id string, req *DashboardRequest) (*DashboardResponse, error) {
	var result DashboardResponse
	err := c.Put(fmt.Sprintf("/dashboards/%s", id), req, &result)
	return &result, err
}

func (c *Client) DeleteDashboard(id string) error {
	return c.Delete(fmt.Sprintf("/dashboards/%s", id))
}
