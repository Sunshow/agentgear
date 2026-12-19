package audio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var errSub2APIAuth = errors.New("sub2api rejected the API key")

type billingClient struct {
	baseURL    string
	httpClient *http.Client
}

func newBillingClient(baseURL string, timeout time.Duration) *billingClient {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &billingClient{
		baseURL: normalizeSub2APIBase(baseURL),
		httpClient: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          32,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: timeout,
			},
		},
	}
}

// normalizeSub2APIBase accepts an origin or a base copied from the API docs
// (for example http://sub2api:8080/api/v3) and returns the root the endpoint
// builders below expect.
func normalizeSub2APIBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	for _, suffix := range []string{"/api/v3", "/v3", "/v1"} {
		if len(base) > len(suffix) && strings.HasSuffix(base, suffix) {
			base = strings.TrimSuffix(base, suffix)
			break
		}
	}
	return strings.TrimRight(base, "/")
}

func (c *billingClient) tasksURL() string {
	return c.baseURL + "/api/v3/contents/generations/tasks"
}

// validateCredential asks sub2api to authenticate the key before AgentGear
// spends an Ark generation on it. /v1/usage is readable by every valid key and
// is available in simple mode as well.
func (c *billingClient) validateCredential(ctx context.Context, key string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/usage", nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("sub2api credential check: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w (HTTP %d)", errSub2APIAuth, response.StatusCode)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("sub2api credential check returned HTTP %d", response.StatusCode)
	}
	return nil
}

// settle performs one full sub2api Seedance billing cycle for a completed
// SeedAudio generation:
//
//  1. POST a Seedance task to sub2api with the tier's billing model alias.
//     sub2api forwards it to this gateway's stub and stores a pending
//     create-time pricing snapshot.
//  2. GET the returned task from sub2api. sub2api polls the stub, sees
//     status=succeeded and bills completion_tokens = duration_ms, then claims
//     the task once and writes the usage record.
//
// The task id handed to the stub is deterministic, so retrying the whole pair
// creates the same sub2api task and cannot charge twice.
func (c *billingClient) settle(ctx context.Context, key string, task *BillingTask) error {
	if c == nil {
		return fmt.Errorf("billing client is nil")
	}
	if task == nil || task.ID == "" || task.BillingModel == "" || task.billingTokens() <= 0 {
		return fmt.Errorf("billing task is incomplete")
	}
	payload := map[string]any{
		"model": task.BillingModel,
		"content": []map[string]string{
			{"type": "text", "text": "seedaudio billing settlement"},
		},
		billingMarker: task.ID,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	createdID, err := c.createTask(ctx, key, body)
	if err != nil {
		return fmt.Errorf("sub2api billing create: %w", err)
	}
	if createdID == "" {
		return fmt.Errorf("sub2api billing create returned an empty task id")
	}
	if err := c.getTask(ctx, key, createdID); err != nil {
		return fmt.Errorf("sub2api billing status: %w", err)
	}
	return nil
}

func (c *billingClient) createTask(ctx context.Context, key string, body []byte) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.tasksURL(), bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	raw, err := readLimited(response.Body, maxStubBody)
	if err != nil {
		return "", fmt.Errorf("read sub2api response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", newBillingHTTPError("create", response.StatusCode, raw)
	}
	var result struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("decode sub2api create response: %w", err)
	}
	return strings.TrimSpace(result.ID), nil
}

func (c *billingClient) getTask(ctx context.Context, key, id string) error {
	endpoint := c.tasksURL() + "/" + url.PathEscape(id)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+key)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	raw, err := readLimited(response.Body, maxStubBody)
	if err != nil {
		return fmt.Errorf("read sub2api status response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return newBillingHTTPError("status", response.StatusCode, raw)
	}
	var result struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return fmt.Errorf("decode sub2api status response: %w", err)
	}
	if result.Status != "succeeded" {
		return fmt.Errorf("sub2api billing task status is %q, want succeeded", result.Status)
	}
	return nil
}

type billingHTTPError struct {
	operation  string
	statusCode int
	message    string
}

func newBillingHTTPError(operation string, statusCode int, body []byte) *billingHTTPError {
	message := strings.TrimSpace(string(body))
	if len(message) > 300 {
		message = message[:300] + "..."
	}
	return &billingHTTPError{operation: operation, statusCode: statusCode, message: message}
}

func (e *billingHTTPError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("sub2api %s returned HTTP %d", e.operation, e.statusCode)
	}
	return fmt.Sprintf("sub2api %s returned HTTP %d: %s", e.operation, e.statusCode, e.message)
}

func readLimited(reader io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return raw, nil
}
