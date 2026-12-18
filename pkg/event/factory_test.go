/****************************************************************************
 * Copyright 2019,2022,2026 Optimizely, Inc. and contributors               *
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

// Package event //
package event

import (
	"context"
	"encoding/json"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/optimizely/go-sdk/v2/pkg/config"
	"github.com/optimizely/go-sdk/v2/pkg/decision"
	"github.com/optimizely/go-sdk/v2/pkg/entities"
)

var testExperiment = entities.Experiment{
	Key:     "background_experiment",
	LayerID: "15399420423",
	ID:      "15402980349",
}

var testVariation = entities.Variation{
	Key: "variation_a",
	ID:  "15410990633",
}

type TestConfig struct {
	config.ProjectConfig
	sendFlagDecisions bool
}

func (TestConfig) GetAttributeByKey(string) (entities.Attribute, error) {
	return entities.Attribute{ID: "100000", Key: "sample_attribute"}, nil
}

func (TestConfig) GetEventByKey(string) (entities.Event, error) {
	return entities.Event{ExperimentIds: []string{"15402980349"}, ID: "15368860886", Key: "sample_conversion"}, nil
}

func (TestConfig) GetFeatureByKey(string) (entities.Feature, error) {
	return entities.Feature{}, nil
}

func (TestConfig) GetProjectID() string {
	return "15389410617"
}
func (TestConfig) GetRevision() string {
	return "7"
}
func (TestConfig) GetAccountID() string {
	return "8362480420"
}
func (TestConfig) GetAnonymizeIP() bool {
	return true
}
func (TestConfig) GetAttributeID(key string) string { // returns "" if there is no id
	return ""
}
func (TestConfig) GetBotFiltering() bool {
	return false
}
func (TestConfig) GetClientName() string {
	return "go-sdk"
}
func (TestConfig) GetClientVersion() string {
	return "1.0.0"
}
func (t TestConfig) SendFlagDecisions() bool {
	return t.sendFlagDecisions
}

func (TestConfig) GetRegion() string {
	return "US"
}

func RandomString(len int) string {
	bytes := make([]byte, len)
	rand.Seed(time.Now().UnixNano())
	for i := 0; i < len; i++ {
		bytes[i] = byte(65 + rand.Intn(25)) //A=65 and Z = 65+25
	}
	return string(bytes)
}

var userID = RandomString(10)
var userContext = entities.UserContext{
	ID:         userID,
	Attributes: map[string]interface{}{"test": "val"},
}

func BuildTestImpressionEvent() UserEvent {
	tc := TestConfig{}
	impressionUserEvent, _ := CreateImpressionUserEvent(tc, testExperiment, &testVariation, userContext, "", testExperiment.Key, "experiment", true, nil)
	return impressionUserEvent
}

func BuildTestConversionEvent() UserEvent {
	tc := TestConfig{}
	conversionUserEvent := CreateConversionUserEvent(tc, entities.Event{ExperimentIds: []string{"15402980349"}, ID: "15368860886", Key: "sample_conversion"}, userContext, make(map[string]interface{}))

	return conversionUserEvent
}

func TestVisitorTimestampMatchesUserEventTimestamp(t *testing.T) {
	impressionUserEvent := BuildTestImpressionEvent()
	visitor := createVisitorFromUserEvent(impressionUserEvent)
	assert.Equal(t, impressionUserEvent.Timestamp, visitor.Snapshots[0].Events[0].Timestamp)
}

func TestCreateEmptyEvent(t *testing.T) {
	impressionUserEvent := BuildTestImpressionEvent()

	impressionUserEvent.Impression = nil
	impressionUserEvent.Conversion = nil

	visitor := createVisitorFromUserEvent(impressionUserEvent)

	assert.Nil(t, visitor.Snapshots)

}

func TestCreateAndSendImpressionEvent(t *testing.T) {
	impressionUserEvent := BuildTestImpressionEvent()
	assert.Equal(t, userContext.ID, impressionUserEvent.VisitorID)
	assert.Equal(t, "experiment", impressionUserEvent.Impression.Metadata.RuleType)
	assert.Equal(t, testVariation.Key, impressionUserEvent.Impression.Metadata.VariationKey)
	assert.Equal(t, testExperiment.Key, impressionUserEvent.Impression.Metadata.RuleKey)

	processor := NewBatchEventProcessor(WithBatchSize(10), WithQueueSize(100),
		WithFlushInterval(10),
		WithEventDispatcher(&MockDispatcher{Events: NewInMemoryQueue(100)}))

	go processor.Start(context.Background())

	processor.ProcessEvent(impressionUserEvent)

	assert.Equal(t, 1, processor.eventsCount())

	time.Sleep(100 * time.Millisecond)

	assert.Equal(t, 0, processor.eventsCount())
}

func TestCreateAndSendConversionEvent(t *testing.T) {

	conversionUserEvent := BuildTestConversionEvent()

	processor := NewBatchEventProcessor(WithFlushInterval(10),
		WithEventDispatcher(&MockDispatcher{Events: NewInMemoryQueue(100)}))

	go processor.Start(context.Background())

	processor.ProcessEvent(conversionUserEvent)

	assert.Equal(t, 1, processor.eventsCount())

	time.Sleep(100 * time.Millisecond)

	assert.Equal(t, 0, processor.eventsCount())
}

func TestCreateConversionEventRevenue(t *testing.T) {
	eventTags := map[string]interface{}{"revenue": 55.0, "value": 25.1}
	tc := TestConfig{}

	conversionUserEvent := CreateConversionUserEvent(tc, entities.Event{ExperimentIds: []string{"15402980349"}, ID: "15368860886", Key: "sample_conversion"}, userContext, eventTags)

	assert.Equal(t, int64(55), *conversionUserEvent.Conversion.Revenue)
	assert.Equal(t, 25.1, *conversionUserEvent.Conversion.Value)

	batch := createBatchEvent(conversionUserEvent, createVisitorFromUserEvent(conversionUserEvent))
	assert.Equal(t, conversionUserEvent.Timestamp, batch.Visitors[0].Snapshots[0].Events[0].Timestamp)
	assert.Equal(t, int64(55), *batch.Visitors[0].Snapshots[0].Events[0].Revenue)
	assert.Equal(t, 25.1, *batch.Visitors[0].Snapshots[0].Events[0].Value)

}

func TestCreateImpressionUserEvent(t *testing.T) {
	tc := TestConfig{}

	scenarios := []struct {
		flagType string
		expected bool
	}{
		{decision.FeatureTest, true},
		{decision.Holdout, true}, // Holdouts should always send impression events
		{"experiment", true},
		{"anything-else", true},
		{decision.Rollout, false},
	}

	for _, scenario := range scenarios {
		userEvent, ok := CreateImpressionUserEvent(tc, testExperiment, &testVariation, userContext, "", testExperiment.Key, scenario.flagType, true, nil)
		assert.Equal(t, ok, scenario.expected)

		if ok {
			metaData := userEvent.Impression.Metadata
			assert.Equal(t, "", metaData.FlagKey)
			assert.Equal(t, testExperiment.Key, metaData.RuleKey)
			assert.Equal(t, scenario.flagType, metaData.RuleType)
			assert.Equal(t, true, metaData.Enabled)
		}
	}

	// nil variation should _always_ return false
	for _, scenario := range scenarios {
		userEvent, ok := CreateImpressionUserEvent(tc, testExperiment, nil, userContext, "", testExperiment.Key, scenario.flagType, false, nil)
		assert.False(t, ok)
		if ok {
			metaData := userEvent.Impression.Metadata
			assert.Equal(t, "", metaData.FlagKey)
			assert.Equal(t, testExperiment.Key, metaData.RuleKey)
			assert.Equal(t, scenario.flagType, metaData.RuleType)
			assert.Equal(t, false, metaData.Enabled)
		}
	}

	// should _always_ return true if sendFlagDecisions is set
	tc.sendFlagDecisions = true
	for _, scenario := range scenarios {
		userEvent, ok := CreateImpressionUserEvent(tc, testExperiment, nil, userContext, "", testExperiment.Key, scenario.flagType, true, nil)
		assert.True(t, ok)
		if ok {
			metaData := userEvent.Impression.Metadata
			assert.Equal(t, "", metaData.FlagKey)
			assert.Equal(t, testExperiment.Key, metaData.RuleKey)
			assert.Equal(t, scenario.flagType, metaData.RuleType)
			assert.Equal(t, true, metaData.Enabled)
		}
	}
}

func TestCreateImpressionUserEventWithCmabUUID(t *testing.T) {
	tc := TestConfig{}

	// Create a test UUID
	testUUID := "test-cmab-uuid-12345"

	// Test with various rule types
	scenarios := []struct {
		flagType string
		enabled  bool
		expected bool
	}{
		{decision.FeatureTest, true, true},
		{decision.Holdout, true, true}, // Holdouts should send impression events
		{"experiment", true, true},
		{"anything-else", true, true},
		{decision.Rollout, true, false}, // Should return false for Rollout
	}

	for _, scenario := range scenarios {
		// Call CreateImpressionUserEvent with CMAB UUID
		userEvent, ok := CreateImpressionUserEvent(
			tc,
			testExperiment,
			&testVariation,
			userContext,
			"test-flag",
			testExperiment.Key,
			scenario.flagType,
			scenario.enabled,
			&testUUID, // Add CMAB UUID
		)

		assert.Equal(t, scenario.expected, ok)

		if ok {
			// Verify basic metadata
			metaData := userEvent.Impression.Metadata
			assert.Equal(t, "test-flag", metaData.FlagKey)
			assert.Equal(t, testExperiment.Key, metaData.RuleKey)
			assert.Equal(t, scenario.flagType, metaData.RuleType)
			assert.Equal(t, scenario.enabled, metaData.Enabled)

			// Verify CMAB UUID
			assert.NotNil(t, metaData.CmabUUID)
			assert.Equal(t, testUUID, *metaData.CmabUUID)
		}
	}

	// Test with nil CMAB UUID - should still work but with nil UUID
	for _, scenario := range scenarios {
		userEvent, ok := CreateImpressionUserEvent(
			tc,
			testExperiment,
			&testVariation,
			userContext,
			"test-flag",
			testExperiment.Key,
			scenario.flagType,
			scenario.enabled,
			nil, // Nil CMAB UUID
		)

		assert.Equal(t, scenario.expected, ok)

		if ok {
			metaData := userEvent.Impression.Metadata
			assert.Nil(t, metaData.CmabUUID, "CmabUUID should be nil when not provided")
		}
	}

	// Test with sendFlagDecisions=true
	tc.sendFlagDecisions = true
	userEvent, ok := CreateImpressionUserEvent(
		tc,
		testExperiment,
		&testVariation,
		userContext,
		"test-flag",
		testExperiment.Key,
		decision.Rollout, // This would normally return false
		true,
		&testUUID,
	)
	assert.True(t, ok)
	metaData := userEvent.Impression.Metadata
	assert.Equal(t, testUUID, *metaData.CmabUUID)
}

func TestCreateImpressionUserEventForHoldout(t *testing.T) {
	tc := TestConfig{}

	// Use numeric IDs in fixtures so the assertions below exercise the
	// variation_id pass-through and the empty-LayerID fallback for
	// campaign_id without entanglement.
	testHoldout := entities.Experiment{
		Key:     "test_holdout",
		LayerID: "",
		ID:      "9876543210",
	}

	testHoldoutVariation := entities.Variation{
		Key: "holdout_variation",
		ID:  "1234567890",
	}

	// Test 1: Holdout with variation should ALWAYS send impression event
	t.Run("holdout with variation sends impression event", func(t *testing.T) {
		userEvent, ok := CreateImpressionUserEvent(
			tc,
			testHoldout,
			&testHoldoutVariation,
			userContext,
			"test_flag",
			testHoldout.Key,
			decision.Holdout,
			false, // enabled is false for holdouts typically
			nil,
		)

		assert.True(t, ok, "Impression event should be created for holdout with variation")
		assert.NotNil(t, userEvent.Impression)
		assert.Equal(t, "test_flag", userEvent.Impression.Metadata.FlagKey)
		assert.Equal(t, testHoldout.Key, userEvent.Impression.Metadata.RuleKey)
		assert.Equal(t, decision.Holdout, userEvent.Impression.Metadata.RuleType)
		assert.Equal(t, false, userEvent.Impression.Metadata.Enabled)
	})

	// Test 2: Holdout with nil variation and SendFlagDecisions=false should NOT send
	t.Run("holdout with nil variation and SendFlagDecisions=false does not send", func(t *testing.T) {
		tc.sendFlagDecisions = false
		userEvent, ok := CreateImpressionUserEvent(
			tc,
			testHoldout,
			nil, // No variation
			userContext,
			"test_flag",
			testHoldout.Key,
			decision.Holdout,
			false,
			nil,
		)

		assert.False(t, ok, "Impression event should NOT be created for holdout without variation when SendFlagDecisions=false")
		assert.Nil(t, userEvent.Impression)
	})

	// Test 3: Holdout with nil variation but SendFlagDecisions=true should send
	t.Run("holdout with nil variation and SendFlagDecisions=true sends event", func(t *testing.T) {
		tc.sendFlagDecisions = true
		userEvent, ok := CreateImpressionUserEvent(
			tc,
			testHoldout,
			nil, // No variation
			userContext,
			"test_flag",
			testHoldout.Key,
			decision.Holdout,
			false,
			nil,
		)

		assert.True(t, ok, "Impression event should be created for holdout even without variation when SendFlagDecisions=true")
		assert.NotNil(t, userEvent.Impression)
		assert.Equal(t, decision.Holdout, userEvent.Impression.Metadata.RuleType)
	})

	// Test 4: Verify holdout impression event structure matches reference SDKs
	t.Run("holdout impression event structure", func(t *testing.T) {
		tc.sendFlagDecisions = false
		userEvent, ok := CreateImpressionUserEvent(
			tc,
			testHoldout,
			&testHoldoutVariation,
			userContext,
			"flag_key",
			"holdout_key",
			decision.Holdout,
			false,
			nil,
		)

		assert.True(t, ok)
		impression := userEvent.Impression

		// Verify core fields
		assert.Equal(t, "flag_key", impression.Metadata.FlagKey)
		assert.Equal(t, "holdout_key", impression.Metadata.RuleKey)
		assert.Equal(t, decision.Holdout, impression.Metadata.RuleType)
		assert.Equal(t, "holdout_variation", impression.Metadata.VariationKey)
		assert.Equal(t, false, impression.Metadata.Enabled)
		assert.Nil(t, impression.Metadata.CmabUUID) // Holdouts don't use CMAB

		// Verify IDs are set correctly
		assert.Equal(t, testHoldoutVariation.ID, impression.VariationID)
		assert.Equal(t, testHoldout.ID, impression.ExperimentID)
		// Holdouts have no LayerID, so the impression's CampaignID is
		// normalized to ExperimentID. EntityID mirrors CampaignID.
		assert.Equal(t, testHoldout.ID, impression.CampaignID)
		assert.Equal(t, testHoldout.ID, impression.EntityID)
	})
}

func TestCreateConversionEventOmitsUnserializableEventTags(t *testing.T) {
	eventTags := map[string]interface{}{
		"value":    math.NaN(),
		"revenue":  55,
		"score":    math.Inf(1),
		"ratio":    float32(math.Inf(-1)),
		"nested":   map[string]interface{}{"x": math.NaN()},
		"callback": func() {},
		"label":    "ok",
	}

	userEvent := CreateConversionUserEvent(TestConfig{}, entities.Event{ID: "15368860886", Key: "sample_conversion"}, userContext, eventTags)

	assert.Equal(t, map[string]interface{}{"revenue": 55, "label": "ok"}, userEvent.Conversion.Tags)
	assert.Equal(t, int64(55), *userEvent.Conversion.Revenue)
	assert.Nil(t, userEvent.Conversion.Value)
	assert.Len(t, eventTags, 7, "the caller's map must not be modified")

	batch := createBatchEvent(userEvent, createVisitorFromUserEvent(userEvent))
	_, err := json.Marshal(batch)
	assert.NoError(t, err)
}
