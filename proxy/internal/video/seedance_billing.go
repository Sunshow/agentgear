package video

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

var errSeedanceSub2APIAuth = errors.New("sub2api rejected the API key")

// seedanceBillingClient talks to the same sub2api Seedance task endpoints a
// normal video client uses. The dedicated stub account on sub2api's side is
// pointed back at this gateway's /stub routes, which answer from the durable
// SeedanceBillingRecord created when the upstream task succeeds.
type seedanceBillingClient struct {
	baseURL    string
	httpClient *http.Client
}

func newSeedanceBillingClient(baseURL string, timeout time.Duration) *seedanceBillingClient {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &seedanceBillingClient{
		baseURL: normalizeSeedanceSub2APIBase(baseURL),
		httpClient: &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				MaxIdleConns:          16,
				IdleConnTimeout:       90 * time.Second,
				ResponseHeaderTimeout: timeout,
			},
		},
	}
}

func normalizeSeedanceSub2APIBase(raw string) string {
	base := strings.TrimRight(strings.TrimSpace(raw), "/")
	for _, suffix := range []string{"/api/v3", "/v3", "/v1"} {
		if len(base) > len(suffix) && strings.HasSuffix(base, suffix) {
			base = strings.TrimRight(strings.TrimSuffix(base, suffix), "/")
			break
		}
	}
	return base
}

func (c *seedanceBillingClient) tasksURL() string {
	return c.baseURL + "/api/v3/contents/generations/tasks"
}

// validateCredential rejects an invalid caller key before a billable video
// task is created. /v1/usage is readable by valid keys in both sub2api modes.
func (c *seedanceBillingClient) validateCredential(ctx context.Context, key string) error {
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
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, seedanceMaxStubBody))
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w (HTTP %d)", errSeedanceSub2APIAuth, response.StatusCode)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("sub2api credential check returned HTTP %d", response.StatusCode)
	}
	return nil
}

// settle charges one completed Seedance generation through sub2api's native
// Seedance billing path. The marker/stub task id is deterministic, so a retry
// of the whole create+get pair cannot create a second charge.
func (c *seedanceBillingClient) settle(ctx context.Context, key string, record *SeedanceBillingRecord) error {
	if c == nil {
		return errors.New("seedance billing client is nil")
	}
	if record == nil || record.ID == "" || record.BillingModel == "" || record.Tokens <= 0 {
		return errors.New("seedance billing record is incomplete")
	}
	payload := map[string]any{
		"model": record.BillingModel,
		"content": []map[string]string{
			{"type": "text", "text": "seedance billing settlement"},
		},
		seedanceBillingMarker: record.ID,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	createdID, err := c.createBillingTask(ctx, key, body)
	if err != nil {
		return fmt.Errorf("sub2api billing create: %w", err)
	}
	if createdID == "" {
		return errors.New("sub2api billing create returned an empty task id")
	}
	if err := c.getBillingTask(ctx, key, createdID); err != nil {
		return fmt.Errorf("sub2api billing status: %w", err)
	}
	return nil
}

func (c *seedanceBillingClient) createBillingTask(ctx context.Context, key string, body []byte) (string, error) {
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
	raw, err := readSeedanceLimited(response.Body, seedanceMaxStubBody)
	if err != nil {
		return "", fmt.Errorf("read sub2api response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", newSeedanceBillingHTTPError("create", response.StatusCode, raw)
	}
	var result struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("decode sub2api create response: %w", err)
	}
	return strings.TrimSpace(result.ID), nil
}

func (c *seedanceBillingClient) getBillingTask(ctx context.Context, key, id string) error {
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
	raw, err := readSeedanceLimited(response.Body, seedanceMaxStubBody)
	if err != nil {
		return fmt.Errorf("read sub2api status response: %w", err)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return newSeedanceBillingHTTPError("status", response.StatusCode, raw)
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

type seedanceBillingHTTPError struct {
	operation  string
	statusCode int
	message    string
}

func newSeedanceBillingHTTPError(operation string, statusCode int, body []byte) *seedanceBillingHTTPError {
	message := strings.TrimSpace(string(body))
	if len(message) > seedanceMaxErrorBody {
		message = message[:seedanceMaxErrorBody] + "..."
	}
	return &seedanceBillingHTTPError{operation: operation, statusCode: statusCode, message: message}
}

func (e *seedanceBillingHTTPError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("sub2api %s returned HTTP %d", e.operation, e.statusCode)
	}
	return fmt.Sprintf("sub2api %s returned HTTP %d: %s", e.operation, e.statusCode, e.message)
}

func readSeedanceLimited(reader io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("response exceeds %d bytes", limit)
	}
	return raw, nil
}
