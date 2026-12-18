/****************************************************************************
 * Copyright 2025-2026, Optimizely, Inc. and contributors                   *
 *                                                                          *
 * Licensed under the Apache License, Version 2.0 (the "License");          *
 * you may not use this file except in compliance with the License.         *
 * You may obtain a copy of the License at                                  *
 *                                                                          *
 *    http://www.apache.org/licenses/LICENSE-2.0                            *
 *                                                                          *
 * Unless required by applicable law or agreed to in writing, software      *
 * distributed under the License is distributed on an "AS IS" BASIS,        *
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied. *
 * See the License for the specific language governing permissions and      *
 * limitations under the License.                                           *
 ***************************************************************************/

// Package cmab //
package cmab

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Mock logger for testing
type mockLogger struct {
	debugFn   func(message string)
	warningFn func(message string)
}

func (m *mockLogger) Debug(message string) {
	if m.debugFn != nil {
		m.debugFn(message)
	}
}

func (m *mockLogger) Info(message string) {}

func (m *mockLogger) Warning(message string) {
	if m.warningFn != nil {
		m.warningFn(message)
	}
}

// Update the Error method to match the expected interface
func (m *mockLogger) Error(message string, err interface{}) {}

func TestDefaultCmabClient_FetchDecision(t *testing.T) {
	// Setup test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Verify request method
		assert.Equal(t, http.MethodPost, r.Method)

		// Verify content type
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		// Parse request body
		var requestBody Request
		err := json.NewDecoder(r.Body).Decode(&requestBody)
		assert.NoError(t, err)

		// Verify request structure
		assert.Len(t, requestBody.Instances, 1)
		instance := requestBody.Instances[0]
		assert.Equal(t, "user123", instance.VisitorID)
		assert.Equal(t, "rule456", instance.ExperimentID)
		assert.Equal(t, "test-uuid", instance.CmabUUID)

		// Verify attributes - check for various types
		assert.Len(t, instance.Attributes, 5)

		// Create a map for easier attribute checking
		attrMap := make(map[string]Attribute)
		for _, attr := range instance.Attributes {
			attrMap[attr.ID] = attr
			assert.Equal(t, "custom_attribute", attr.Type)
		}

		// Check string attribute
		assert.Contains(t, attrMap, "string_attr")
		assert.Equal(t, "string value", attrMap["string_attr"].Value)

		// Check int attribute
		assert.Contains(t, attrMap, "int_attr")
		assert.Equal(t, float64(42), attrMap["int_attr"].Value) // JSON numbers are float64

		// Check float attribute
		assert.Contains(t, attrMap, "float_attr")
		assert.Equal(t, 3.14, attrMap["float_attr"].Value)

		// Check bool attribute
		assert.Contains(t, attrMap, "bool_attr")
		assert.Equal(t, true, attrMap["bool_attr"].Value)

		// Check null attribute
		assert.Contains(t, attrMap, "null_attr")
		assert.Nil(t, attrMap["null_attr"].Value)

		// Return response
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		response := Response{
			Predictions: []Prediction{
				{
					VariationID: "var123",
				},
			},
		}
		json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	// Create client with custom endpoint
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		PredictionEndpointTemplate: server.URL + "/%s",
	})

	// Test with various attribute types
	attributes := map[string]interface{}{
		"string_attr": "string value",
		"int_attr":    42,
		"float_attr":  3.14,
		"bool_attr":   true,
		"null_attr":   nil,
	}

	variationID, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

	// Verify results
	assert.NoError(t, err)
	assert.Equal(t, "var123", variationID)
}

func TestDefaultCmabClient_FetchDecision_WithRetry(t *testing.T) {
	// Setup counter for tracking request attempts
	requestCount := 0

	// Setup test server that fails initially then succeeds
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++

		// Verify request method and content type
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "application/json", r.Header.Get("Content-Type"))

		// Parse request body to verify it's consistent across retries
		body, err := io.ReadAll(r.Body)
		assert.NoError(t, err)

		var requestBody Request
		err = json.Unmarshal(body, &requestBody)
		assert.NoError(t, err)

		// Verify request structure is consistent
		assert.Len(t, requestBody.Instances, 1)
		instance := requestBody.Instances[0]
		assert.Equal(t, "user123", instance.VisitorID)
		assert.Equal(t, "rule456", instance.ExperimentID)
		assert.Equal(t, "test-uuid", instance.CmabUUID)

		// First two requests fail, third succeeds
		if requestCount <= 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		// Return success response on third attempt
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		response := Response{
			Predictions: []Prediction{
				{
					VariationID: "var123",
				},
			},
		}
		json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	// Create client with custom endpoint and retry config
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		RetryConfig: &RetryConfig{
			MaxRetries:        5,
			InitialBackoff:    10 * time.Millisecond, // Short backoff for testing
			MaxBackoff:        100 * time.Millisecond,
			BackoffMultiplier: 2.0,
		},
		PredictionEndpointTemplate: server.URL + "/%s",
	})

	// Test fetch decision with retry
	attributes := map[string]interface{}{
		"browser":  "chrome",
		"isMobile": true,
	}

	startTime := time.Now()
	variationID, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")
	duration := time.Since(startTime)

	// Verify results
	assert.NoError(t, err)
	assert.Equal(t, "var123", variationID)
	assert.Equal(t, 3, requestCount, "Expected 3 request attempts")

	// Verify that backoff was applied (at least some delay between requests)
	assert.True(t, duration >= 30*time.Millisecond, "Expected some backoff delay between requests")
}

func TestDefaultCmabClient_FetchDecision_ExhaustedRetries(t *testing.T) {
	// Setup counter for tracking request attempts
	requestCount := 0

	// Setup test server that always fails
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	// Create client with custom endpoint and retry config
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		RetryConfig: &RetryConfig{
			MaxRetries:        2, // Allow 2 retries (3 total attempts)
			InitialBackoff:    10 * time.Millisecond,
			MaxBackoff:        100 * time.Millisecond,
			BackoffMultiplier: 2.0,
		},
		PredictionEndpointTemplate: server.URL + "/%s",
	})

	// Test fetch decision with exhausted retries
	attributes := map[string]interface{}{
		"browser":  "chrome",
		"isMobile": true,
	}

	variationID, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

	t.Logf("Actual error: %q", err.Error())
	t.Logf("Request count: %d", requestCount)

	// Verify results
	assert.Error(t, err)
	assert.Equal(t, "", variationID)
	assert.Equal(t, 3, requestCount, "Expected 3 request attempts (initial + 2 retries)")

	// Verify results
	assert.Error(t, err)
	assert.Equal(t, "", variationID)
	assert.Equal(t, 3, requestCount, "Expected 3 request attempts (initial + 2 retries)")
	assert.Contains(t, err.Error(), "failed to fetch CMAB decision after 2 attempts")
	assert.Contains(t, err.Error(), "non-success status code: 500")
}

func TestDefaultCmabClient_FetchDecision_NoRetryConfig(t *testing.T) {
	// Setup counter for tracking request attempts
	requestCount := 0

	// Setup test server that fails
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	// Create client with custom endpoint but no retry config
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		RetryConfig:                nil, // Explicitly set to nil to override default
		PredictionEndpointTemplate: server.URL + "/%s",
	})

	// Test fetch decision without retry config
	attributes := map[string]interface{}{
		"browser": "chrome",
	}

	_, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

	// Verify results
	assert.Error(t, err)
	assert.Equal(t, 1, requestCount, "Expected only 1 request attempt without retry config")
}

func TestDefaultCmabClient_FetchDecision_InvalidResponse(t *testing.T) {
	// Test cases for invalid responses
	testCases := []struct {
		name           string
		responseBody   string
		expectedErrMsg string
	}{
		{
			name:           "Empty predictions array",
			responseBody:   `{"predictions": []}`,
			expectedErrMsg: "invalid CMAB response",
		},
		{
			name:           "Missing variation_id",
			responseBody:   `{"predictions": [{"some_field": "value"}]}`,
			expectedErrMsg: "invalid CMAB response",
		},
		{
			name:           "Empty variation_id",
			responseBody:   `{"predictions": [{"variation_id": ""}]}`,
			expectedErrMsg: "invalid CMAB response",
		},
		{
			name:           "Invalid JSON",
			responseBody:   `{invalid json`,
			expectedErrMsg: "failed to unmarshal CMAB response",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			// Setup test server that returns the test case response
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				w.Write([]byte(tc.responseBody))
			}))
			defer server.Close()

			// Create client with custom endpoint
			client := NewDefaultCmabClient(ClientOptions{
				HTTPClient: &http.Client{
					Timeout: 5 * time.Second,
				},
				PredictionEndpointTemplate: server.URL + "/%s",
			})

			// Test fetch decision with invalid response
			attributes := map[string]interface{}{
				"browser": "chrome",
			}

			_, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

			// Verify results
			assert.Error(t, err)
			assert.Contains(t, err.Error(), tc.expectedErrMsg)
		})
	}
}

func TestDefaultCmabClient_FetchDecision_NetworkErrors(t *testing.T) {
	// Create a custom logger that captures log messages to verify retries
	retryAttempted := false
	mockLogger := &mockLogger{
		warningFn: func(message string) {
			if strings.Contains(message, "CMAB API request failed (attempt") {
				retryAttempted = true
			}
		},
	}

	// Create client with non-existent server to simulate network errors
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 100 * time.Millisecond, // Short timeout to fail quickly
		},
		RetryConfig: &RetryConfig{
			MaxRetries:        1,
			InitialBackoff:    10 * time.Millisecond,
			MaxBackoff:        100 * time.Millisecond,
			BackoffMultiplier: 2.0,
		},
		Logger:                     mockLogger,
		PredictionEndpointTemplate: "http://non-existent-server.example.com/%s",
	})

	// Test fetch decision with network error
	attributes := map[string]interface{}{
		"browser": "chrome",
	}

	_, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

	// Verify results
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "failed to fetch CMAB decision after 1 attempts")

	// Verify that retry was attempted by checking if the warning log was produced
	assert.True(t, retryAttempted, "Expected retry to be attempted")
}

func TestDefaultCmabClient_ExponentialBackoff(t *testing.T) {
	// Setup test server that tracks request times
	requestTimes := []time.Time{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestTimes = append(requestTimes, time.Now())

		// First 3 requests fail, 4th succeeds
		if len(requestTimes) < 4 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		// Return success response
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		response := Response{
			Predictions: []Prediction{
				{
					VariationID: "var123",
				},
			},
		}
		json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	// Create client with custom endpoint and specific retry config
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		RetryConfig: &RetryConfig{
			MaxRetries:        5,
			InitialBackoff:    50 * time.Millisecond,
			MaxBackoff:        1 * time.Second,
			BackoffMultiplier: 2.0,
		},
		PredictionEndpointTemplate: server.URL + "/%s",
	})

	// Test fetch decision with exponential backoff
	attributes := map[string]interface{}{
		"browser": "chrome",
	}

	variationID, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

	// Verify results
	require.NoError(t, err)
	assert.Equal(t, "var123", variationID)
	assert.Equal(t, 4, len(requestTimes), "Expected 4 request attempts")

	// Verify exponential backoff intervals
	// First request happens immediately, then we should see increasing intervals
	if len(requestTimes) >= 4 {
		interval1 := requestTimes[1].Sub(requestTimes[0])
		interval2 := requestTimes[2].Sub(requestTimes[1])
		interval3 := requestTimes[3].Sub(requestTimes[2])

		// Each interval should be approximately double the previous one
		// Allow some margin for test execution timing variations
		assert.True(t, interval1 >= 50*time.Millisecond, "First backoff should be at least initialBackoff")
		assert.True(t, interval2 >= 100*time.Millisecond, "Second backoff should be at least 2x initialBackoff")
		assert.True(t, interval3 >= 200*time.Millisecond, "Third backoff should be at least 4x initialBackoff")

		// Verify increasing pattern
		assert.True(t, interval2 > interval1, "Backoff intervals should increase")
		assert.True(t, interval3 > interval2, "Backoff intervals should increase")
	}
}

func TestNewDefaultCmabClient_DefaultValues(t *testing.T) {
	// Test with empty options
	client := NewDefaultCmabClient(ClientOptions{})

	// Verify default values
	assert.NotNil(t, client.httpClient)
	assert.Nil(t, client.retryConfig) // retryConfig should be nil by default
	assert.NotNil(t, client.logger)
}

func TestDefaultCmabClient_LoggingBehavior(t *testing.T) {
	// Create a custom logger that captures log messages
	logMessages := []string{}
	mockLogger := &mockLogger{
		debugFn: func(message string) {
			logMessages = append(logMessages, "DEBUG: "+message)
		},
		warningFn: func(message string) {
			logMessages = append(logMessages, "WARNING: "+message)
		},
	}

	// Setup test server that fails then succeeds
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++

		if requestCount == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `{"predictions":[{"variation_id":"var123"}]}`)
	}))
	defer server.Close()

	// Create client with custom logger
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
		},
		RetryConfig: &RetryConfig{
			MaxRetries:        1,
			InitialBackoff:    10 * time.Millisecond,
			MaxBackoff:        100 * time.Millisecond,
			BackoffMultiplier: 2.0,
		},
		Logger:                     mockLogger,
		PredictionEndpointTemplate: server.URL + "/%s",
	})

	// Test fetch decision
	attributes := map[string]interface{}{
		"browser": "chrome",
	}

	_, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")
	assert.NoError(t, err)

	// Verify log messages
	assert.True(t, len(logMessages) >= 2, "Expected at least 2 log messages")

	// Check for retry warning
	foundRetryWarning := false
	foundBackoffDebug := false
	for _, msg := range logMessages {
		if strings.Contains(msg, "WARNING") && strings.Contains(msg, "CMAB API request failed") {
			foundRetryWarning = true
		}
		if strings.Contains(msg, "DEBUG") && strings.Contains(msg, "CMAB request retry") {
			foundBackoffDebug = true
		}
	}

	assert.True(t, foundRetryWarning, "Expected warning log about API request failure")
	assert.True(t, foundBackoffDebug, "Expected debug log about retry backoff")
}

func TestDefaultCmabClient_NonSuccessStatusCode(t *testing.T) {
	// Setup test server that returns different non-2xx status codes
	testCases := []struct {
		name       string
		statusCode int
		statusText string
	}{
		{"BadRequest", http.StatusBadRequest, "Bad Request"},
		{"Unauthorized", http.StatusUnauthorized, "Unauthorized"},
		{"Forbidden", http.StatusForbidden, "Forbidden"},
		{"NotFound", http.StatusNotFound, "Not Found"},
		{"InternalServerError", http.StatusInternalServerError, "Internal Server Error"},
		{"ServiceUnavailable", http.StatusServiceUnavailable, "Service Unavailable"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.statusCode)
				w.Write([]byte(tc.statusText))
			}))
			defer server.Close()

			// Create client with custom endpoint and no retries
			client := NewDefaultCmabClient(ClientOptions{
				HTTPClient: &http.Client{
					Timeout: 5 * time.Second,
				},
				PredictionEndpointTemplate: server.URL + "/%s",
				// No retry config to simplify the test
			})

			// Test fetch decision
			attributes := map[string]interface{}{
				"browser": "chrome",
			}

			variationID, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

			// Verify results
			assert.Error(t, err, "Expected error for non-success status code")
			assert.Equal(t, "", variationID, "Expected empty variation ID for error response")
			assert.Contains(t, err.Error(), "non-success status code")
			assert.Contains(t, err.Error(), fmt.Sprintf("%d", tc.statusCode))
		})
	}
}
func TestDefaultCmabClient_CustomPredictionEndpoint(t *testing.T) {
	// Setup test server
	customEndpointCalled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		customEndpointCalled = true
		// Verify the URL path contains the rule ID
		assert.Contains(t, r.URL.Path, "rule456")

		// Return a valid response
		response := Response{
			Predictions: []Prediction{
				{VariationID: "variation789"},
			},
		}
		json.NewEncoder(w).Encode(response)
	}))
	defer server.Close()

	// Create client with custom prediction endpoint
	customEndpoint := server.URL + "/custom/predict/%s"
	client := NewDefaultCmabClient(ClientOptions{
		PredictionEndpointTemplate: customEndpoint,
	})

	// Test fetch decision
	attributes := map[string]interface{}{
		"age": 25,
	}

	variationID, err := client.FetchDecision("rule456", "user123", attributes, "test-uuid", "")

	// Verify results
	assert.NoError(t, err)
	assert.Equal(t, "variation789", variationID)
	assert.True(t, customEndpointCalled, "Custom endpoint should have been called")
}

func TestDefaultCmabClient_DefaultPredictionEndpointTemplate(t *testing.T) {
	client := NewDefaultCmabClient(ClientOptions{})

	assert.Empty(t, client.predictionEndpoint)
	assert.Equal(t, DefaultPredictionEndpointTemplate, client.predictionEndpointTemplate(""))
}

func TestDefaultCmabClient_EmptyPredictionEndpointUsesDefault(t *testing.T) {
	client := NewDefaultCmabClient(ClientOptions{
		PredictionEndpointTemplate: "",
	})

	assert.Empty(t, client.predictionEndpoint)
	assert.Equal(t, DefaultPredictionEndpointTemplate, client.predictionEndpointTemplate(""))
}

func TestDefaultCmabClient_PredictionEndpointTemplateByRegion(t *testing.T) {
	const proxyTemplate = "https://proxy.example.com/%s"
	testCases := []struct {
		name           string
		customTemplate string
		region         string
		expected       string
	}{
		{name: "no region uses default", region: "", expected: DefaultPredictionEndpointTemplate},
		{name: "US region", region: "US", expected: USPredictionEndpointTemplate},
		{name: "EU region", region: "EU", expected: EUPredictionEndpointTemplate},
		{name: "lowercase EU region", region: "eu", expected: EUPredictionEndpointTemplate},
		{name: "unknown region falls back to default", region: "AP", expected: DefaultPredictionEndpointTemplate},
		{name: "custom template overrides EU region", customTemplate: proxyTemplate, region: "EU", expected: proxyTemplate},
		{name: "custom template overrides no region", customTemplate: proxyTemplate, region: "", expected: proxyTemplate},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			client := NewDefaultCmabClient(ClientOptions{PredictionEndpointTemplate: tc.customTemplate})
			assert.Equal(t, tc.expected, client.predictionEndpointTemplate(tc.region))
		})
	}
}

type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func stubResponse(req *http.Request, statusCode int, body string) *http.Response {
	return &http.Response{
		StatusCode: statusCode,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    req,
	}
}

const stubPredictionBody = `{"predictions":[{"variation_id":"variation789"}]}`

func TestDefaultCmabClient_FetchDecision_UsesRegionalEndpoint(t *testing.T) {
	const (
		usURL     = "https://prediction.cmab.optimizely.com/predict/rule456"
		euURL     = "https://eu.prediction.cmab.optimizely.com/predict/rule456"
		proxyTmpl = "https://proxy.example.com/predict/%s"
		proxyURL  = "https://proxy.example.com/predict/rule456"
	)
	testCases := []struct {
		name           string
		customTemplate string
		region         string
		expectedURL    string
	}{
		{name: "no region", region: "", expectedURL: usURL},
		{name: "US", region: "US", expectedURL: usURL},
		{name: "lowercase us", region: "us", expectedURL: usURL},
		{name: "EU", region: "EU", expectedURL: euURL},
		{name: "lowercase eu", region: "eu", expectedURL: euURL},
		{name: "unknown region", region: "AP", expectedURL: usURL},
		{name: "custom template with no region", customTemplate: proxyTmpl, region: "", expectedURL: proxyURL},
		{name: "custom template with US", customTemplate: proxyTmpl, region: "US", expectedURL: proxyURL},
		{name: "custom template with EU", customTemplate: proxyTmpl, region: "EU", expectedURL: proxyURL},
		{name: "custom template with unknown region", customTemplate: proxyTmpl, region: "AP", expectedURL: proxyURL},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			var requestedURLs []string
			client := NewDefaultCmabClient(ClientOptions{
				HTTPClient: &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					requestedURLs = append(requestedURLs, req.URL.String())
					return stubResponse(req, http.StatusOK, stubPredictionBody), nil
				})},
				PredictionEndpointTemplate: tc.customTemplate,
			})

			variationID, err := client.FetchDecision("rule456", "user123", map[string]interface{}{}, "test-uuid", tc.region)

			require.NoError(t, err)
			assert.Equal(t, "variation789", variationID)
			assert.Equal(t, []string{tc.expectedURL}, requestedURLs)
		})
	}
}

func TestDefaultCmabClient_FetchDecision_RetriesUseSameRegionalEndpoint(t *testing.T) {
	attempts := 0
	var requestedURLs []string
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			attempts++
			requestedURLs = append(requestedURLs, req.URL.String())
			if attempts <= 2 {
				return stubResponse(req, http.StatusInternalServerError, ""), nil
			}
			return stubResponse(req, http.StatusOK, stubPredictionBody), nil
		})},
		RetryConfig: &RetryConfig{MaxRetries: 2, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, BackoffMultiplier: 1},
	})

	variationID, err := client.FetchDecision("rule456", "user123", map[string]interface{}{}, "test-uuid", "EU")

	require.NoError(t, err)
	assert.Equal(t, "variation789", variationID)
	expectedURL := "https://eu.prediction.cmab.optimizely.com/predict/rule456"
	assert.Equal(t, []string{expectedURL, expectedURL, expectedURL}, requestedURLs)
}

func TestDefaultCmabClient_FetchDecision_ExhaustedRetriesUseSameRegionalEndpoint(t *testing.T) {
	var requestedURLs []string
	client := NewDefaultCmabClient(ClientOptions{
		HTTPClient: &http.Client{Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
			requestedURLs = append(requestedURLs, req.URL.String())
			return stubResponse(req, http.StatusServiceUnavailable, ""), nil
		})},
		RetryConfig: &RetryConfig{MaxRetries: 1, InitialBackoff: time.Millisecond, MaxBackoff: time.Millisecond, BackoffMultiplier: 1},
	})

	variationID, err := client.FetchDecision("rule456", "user123", map[string]interface{}{}, "test-uuid", "eu")

	require.Error(t, err)
	assert.Empty(t, variationID)
	expectedURL := "https://eu.prediction.cmab.optimizely.com/predict/rule456"
	assert.Equal(t, []string{expectedURL, expectedURL}, requestedURLs)
}

func TestIsSupportedRegion(t *testing.T) {
	for _, region := range []string{"US", "us", "Us", "EU", "eu", "Eu"} {
		assert.True(t, IsSupportedRegion(region), region)
	}
	for _, region := range []string{"AP", "ap", "JP", "", "EUROPE"} {
		assert.False(t, IsSupportedRegion(region), region)
	}
}
