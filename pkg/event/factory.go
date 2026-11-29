/****************************************************************************
 * Copyright 2019-2020,2022,2026 Optimizely, Inc. and contributors          *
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
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	guuid "github.com/google/uuid"
	jsoniter "github.com/json-iterator/go"

	"github.com/optimizely/go-sdk/v2/pkg/config"
	decisionPkg "github.com/optimizely/go-sdk/v2/pkg/decision"
	"github.com/optimizely/go-sdk/v2/pkg/entities"
	"github.com/optimizely/go-sdk/v2/pkg/logging"
	"github.com/optimizely/go-sdk/v2/pkg/utils"
)

const impressionKey string = "campaign_activated"
const attributeType = "custom"
const specialPrefix = "$opt_"
const botFilteringKey = "$opt_bot_filtering"
const revenueKey = "revenue"
const valueKey = "value"

// SupportedRegions maps of supported regions for event endpoints
var SupportedRegions = map[string]bool{"US": true, "EU": true}

func getEventEndPoint(region, eventEndPoint string) string {
	if eventEndPoint != "" {
		return eventEndPoint
	}

	region = strings.ToUpper(region)

	if !SupportedRegions[region] {
		log.Print("Unsupported region provided for event endpoint. Defaulting to US.")
		region = "US"
	}

	return EventEndPoints[region]
}

func createLogEvent(event Batch, eventEndPoint string) LogEvent {
	eventEndPoint = getEventEndPoint(event.Region, eventEndPoint)
	return LogEvent{EndPoint: eventEndPoint, Event: event}
}

func makeTimestamp() int64 {
	return time.Now().UnixNano() / int64(time.Millisecond)
}

// CreateEventContext creates and returns EventContext
func CreateEventContext(projectConfig config.ProjectConfig) Context {
	context := Context{}
	context.ProjectID = projectConfig.GetProjectID()
	context.Revision = projectConfig.GetRevision()
	context.AccountID = projectConfig.GetAccountID()
	context.ClientName = ClientName
	context.ClientVersion = Version
	context.AnonymizeIP = projectConfig.GetAnonymizeIP()
	context.BotFiltering = projectConfig.GetBotFiltering()
	context.Region = projectConfig.GetRegion()

	return context
}

func createImpressionEvent(
	projectConfig config.ProjectConfig,
	experiment entities.Experiment,
	variation *entities.Variation,
	attributes map[string]interface{},
	flagKey, ruleKey, ruleType string, enabled bool,
	cmabUUID *string,
) ImpressionEvent {

	metadata := DecisionMetadata{
		FlagKey:  flagKey,
		RuleKey:  ruleKey,
		RuleType: ruleType,
		Enabled:  enabled,
		CmabUUID: cmabUUID,
	}

	var variationID string
	if variation != nil {
		metadata.VariationKey = variation.Key
		variationID = variation.ID
	}

	// entity_id mirrors the normalized campaign_id so both fields are
	// byte-equivalent on the wire.
	normalizedCampaignID := NormalizeCampaignID(experiment.LayerID, experiment.ID)

	event := ImpressionEvent{
		Attributes:   getEventAttributes(projectConfig, attributes),
		CampaignID:   normalizedCampaignID,
		EntityID:     normalizedCampaignID,
		ExperimentID: experiment.ID,
		Key:          impressionKey,
		Metadata:     metadata,
		VariationID:  variationID,
	}

	return event
}

// CreateImpressionUserEvent creates and returns ImpressionEvent for user
func CreateImpressionUserEvent(
	projectConfig config.ProjectConfig,
	experiment entities.Experiment,
	variation *entities.Variation,
	userContext entities.UserContext,
	flagKey, ruleKey, ruleType string,
	enabled bool,
	cmabUUID *string,
) (UserEvent, bool) {

	// Determine if we should send impression event based on decision source
	shouldSendImpression := false
	switch ruleType {
	case decisionPkg.FeatureTest:
		shouldSendImpression = true
	case decisionPkg.Holdout:
		shouldSendImpression = true // Always send for holdouts (matches Swift/JS reference implementations)
	case decisionPkg.Rollout:
		shouldSendImpression = projectConfig.SendFlagDecisions()
	default:
		// For backward compatibility, send events for unknown rule types (e.g., "experiment")
		shouldSendImpression = true
	}

	// Don't send if user wasn't bucketed and SendFlagDecisions is disabled
	if variation == nil && !projectConfig.SendFlagDecisions() {
		shouldSendImpression = false
	}

	if !shouldSendImpression {
		return UserEvent{}, false
	}

	impression := createImpressionEvent(
		projectConfig,
		experiment,
		variation,
		userContext.Attributes,
		flagKey,
		ruleKey,
		ruleType,
		enabled,
		cmabUUID,
	)

	userEvent := UserEvent{}
	userEvent.Timestamp = makeTimestamp()
	userEvent.VisitorID = userContext.ID
	userEvent.UUID = guuid.New().String()
	userEvent.Impression = &impression
	userEvent.EventContext = CreateEventContext(projectConfig)

	return userEvent, true
}

// create an impression visitor
func createImpressionVisitor(userEvent UserEvent) Visitor {
	// Re-normalize at the wire-payload boundary as defense-in-depth so
	// callers that mutate the ImpressionEvent before dispatch still produce
	// a valid payload. Idempotent for already-normalized values.
	normalizedCampaignID := NormalizeCampaignID(userEvent.Impression.CampaignID, userEvent.Impression.ExperimentID)

	decision := Decision{}
	decision.CampaignID = normalizedCampaignID
	decision.ExperimentID = userEvent.Impression.ExperimentID
	decision.VariationID = NormalizeVariationID(userEvent.Impression.VariationID)
	decision.Metadata = userEvent.Impression.Metadata

	dispatchEvent := SnapshotEvent{}
	dispatchEvent.Timestamp = userEvent.Timestamp
	dispatchEvent.Key = userEvent.Impression.Key
	// FR-009: entity_id for impression events must equal decisions[].campaign_id
	// byte-for-byte. Reuse the normalized value rather than re-reading
	// userEvent.Impression.EntityID so the two fields cannot drift apart.
	dispatchEvent.EntityID = normalizedCampaignID
	dispatchEvent.UUID = guuid.New().String()
	dispatchEvent.Tags = make(map[string]interface{})

	visitor := createVisitor(userEvent, userEvent.Impression.Attributes, []Decision{decision}, []SnapshotEvent{dispatchEvent})

	return visitor
}

// create a conversion event
func createConversionEvent(projectConfig config.ProjectConfig, event entities.Event, attributes, eventTags map[string]interface{}) ConversionEvent {
	conversion := ConversionEvent{}

	conversion.Key = event.Key
	conversion.EntityID = event.ID
	conversion.Tags = getSerializableEventTags(eventTags)
	conversion.Attributes = getEventAttributes(projectConfig, attributes)

	return conversion
}

// getSerializableEventTags leaves out tags that have no JSON representation (e.g. NaN or Inf floats).
// A single such tag would make the whole log event fail to serialize and stay at the head of the dispatch queue.
func getSerializableEventTags(eventTags map[string]interface{}) map[string]interface{} {
	var invalidKeys []string
	for key, value := range eventTags {
		if _, err := jsoniter.ConfigCompatibleWithStandardLibrary.Marshal(value); err != nil {
			invalidKeys = append(invalidKeys, key)
		}
	}
	if len(invalidKeys) == 0 {
		return eventTags
	}

	// copy so that the caller's map is not modified
	tags := make(map[string]interface{}, len(eventTags))
	for key, value := range eventTags {
		tags[key] = value
	}
	logger := logging.GetLogger("", "EventFactory")
	for _, key := range invalidKeys {
		logger.Warning(fmt.Sprintf("Event tag %q cannot be serialized to JSON and will not be sent", key))
		delete(tags, key)
	}
	return tags
}

// CreateConversionUserEvent creates and returns ConversionEvent for user
func CreateConversionUserEvent(projectConfig config.ProjectConfig, event entities.Event, userContext entities.UserContext, eventTags map[string]interface{}) UserEvent {

	userEvent := UserEvent{}
	userEvent.Timestamp = makeTimestamp()
	userEvent.VisitorID = userContext.ID
	userEvent.UUID = guuid.New().String()

	userEvent.EventContext = CreateEventContext(projectConfig)
	conversion := createConversionEvent(projectConfig, event, userContext.Attributes, eventTags)
	revenue, err := getRevenueValue(conversion.Tags)
	if err == nil {
		conversion.Revenue = &revenue
	}
	// get value if available
	value, err := getTagValue(conversion.Tags)
	if err == nil {
		conversion.Value = &value
	}
	userEvent.Conversion = &conversion

	return userEvent

}

// create visitor from user event
func createVisitorFromUserEvent(event UserEvent) Visitor {
	if event.Impression != nil {
		return createImpressionVisitor(event)
	}
	if event.Conversion != nil {
		return createConversionVisitor(event)
	}

	return Visitor{}
}

// create a conversion visitor
func createConversionVisitor(userEvent UserEvent) Visitor {

	dispatchEvent := SnapshotEvent{}
	dispatchEvent.Timestamp = userEvent.Timestamp
	dispatchEvent.Key = userEvent.Conversion.Key
	dispatchEvent.EntityID = userEvent.Conversion.EntityID
	dispatchEvent.UUID = userEvent.UUID
	dispatchEvent.Tags = userEvent.Conversion.Tags
	if userEvent.Conversion.Revenue != nil {
		dispatchEvent.Revenue = userEvent.Conversion.Revenue
	}
	if userEvent.Conversion.Value != nil {
		dispatchEvent.Value = userEvent.Conversion.Value
	}

	visitor := createVisitor(userEvent, userEvent.Conversion.Attributes, []Decision{}, []SnapshotEvent{dispatchEvent})

	return visitor
}

// create a visitor
func createVisitor(userEvent UserEvent, attributes []VisitorAttribute,
	decisions []Decision,
	dispatchEvents []SnapshotEvent) Visitor {
	snapShot := Snapshot{}
	snapShot.Decisions = decisions
	snapShot.Events = dispatchEvents

	eventAttributes := attributes

	visitor := Visitor{}

	visitor.Attributes = eventAttributes
	visitor.Snapshots = []Snapshot{snapShot}
	visitor.VisitorID = userEvent.VisitorID

	return visitor
}

// create a batch event with visitor
func createBatchEvent(userEvent UserEvent, visitor Visitor) Batch {

	eventBatch := Batch{}
	eventBatch.ProjectID = userEvent.EventContext.ProjectID
	eventBatch.Revision = userEvent.EventContext.Revision
	eventBatch.AccountID = userEvent.EventContext.AccountID
	eventBatch.Visitors = []Visitor{visitor}
	eventBatch.ClientName = userEvent.EventContext.ClientName
	eventBatch.ClientVersion = userEvent.EventContext.ClientVersion
	eventBatch.AnonymizeIP = userEvent.EventContext.AnonymizeIP
	eventBatch.EnrichDecisions = true
	eventBatch.Region = userEvent.EventContext.Region

	return eventBatch
}

// get visitor attributes from user attributes
func getEventAttributes(projectConfig config.ProjectConfig, attributes map[string]interface{}) []VisitorAttribute {
	var eventAttributes = []VisitorAttribute{}

	for key, value := range attributes {
		if !utils.IsValidAttribute(value) {
			continue
		}
		visitorAttribute := VisitorAttribute{}
		attribute, _ := projectConfig.GetAttributeByKey(key)

		switch {
		case attribute.ID != "":
			visitorAttribute.EntityID = attribute.ID
		case strings.HasPrefix(key, specialPrefix):
			visitorAttribute.EntityID = key
		default:
			continue
		}
		visitorAttribute.Key = key
		visitorAttribute.Value = value
		visitorAttribute.AttributeType = attributeType

		eventAttributes = append(eventAttributes, visitorAttribute)
	}

	visitorAttribute := VisitorAttribute{}
	visitorAttribute.Value = projectConfig.GetBotFiltering()
	visitorAttribute.AttributeType = attributeType
	visitorAttribute.Key = botFilteringKey
	visitorAttribute.EntityID = botFilteringKey
	eventAttributes = append(eventAttributes, visitorAttribute)

	return eventAttributes
}

// get revenue attribute
func getRevenueValue(eventTags map[string]interface{}) (int64, error) {
	if value, ok := eventTags[revenueKey]; ok {
		return utils.GetIntValue(value)
	}

	return 0, errors.New("no event tag found for revenue")
}

// get a value attribute
func getTagValue(eventTags map[string]interface{}) (float64, error) {
	if value, ok := eventTags[valueKey]; ok {
		return utils.GetFloatValue(value)
	}

	return 0, errors.New("no event tag found for value")
}
