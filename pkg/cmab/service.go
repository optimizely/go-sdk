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
	"strconv"
	"sync"

	"github.com/google/uuid"
	"github.com/optimizely/go-sdk/v2/pkg/cache"
	"github.com/optimizely/go-sdk/v2/pkg/config"
	"github.com/optimizely/go-sdk/v2/pkg/decide"
	"github.com/optimizely/go-sdk/v2/pkg/entities"
	"github.com/optimizely/go-sdk/v2/pkg/logging"
	"github.com/twmb/murmur3"
)

const (
	// NumLockStripes defines the number of mutexes for lock striping to reduce contention
	NumLockStripes = 1000
)

// DefaultCmabService implements the CmabService interface
type DefaultCmabService struct {
	cmabCache  cache.CacheWithRemove
	cmabClient Client
	logger     logging.OptimizelyLogProducer
	// Lock striping to prevent race conditions in concurrent CMAB requests
	locks [NumLockStripes]sync.Mutex
}

// getLockIndex calculates the lock index for a given user and rule combination
func (s *DefaultCmabService) getLockIndex(userID, ruleID string) int {
	// Create a hash of userID + ruleID for consistent lock selection
	hasher := murmur3.New32()
	_, _ = hasher.Write([]byte(userID + ruleID)) // murmur3 Write never returns an error
	return int(hasher.Sum32() % NumLockStripes)
}

// ServiceOptions defines options for creating a CMAB service
type ServiceOptions struct {
	Logger     logging.OptimizelyLogProducer
	CmabCache  cache.CacheWithRemove
	CmabClient Client
}

// NewDefaultCmabService creates a new instance of DefaultCmabService
func NewDefaultCmabService(options ServiceOptions) *DefaultCmabService {
	logger := options.Logger
	if logger == nil {
		logger = logging.GetLogger("", "DefaultCmabService")
	}

	return &DefaultCmabService{
		cmabCache:  options.CmabCache,
		cmabClient: options.CmabClient,
		logger:     logger,
	}
}

// GetDecision returns a CMAB decision for the given rule and user context
func (s *DefaultCmabService) GetDecision(
	projectConfig config.ProjectConfig,
	userContext entities.UserContext,
	ruleID string,
	options *decide.Options,
) (Decision, error) {
	// Use lock striping to prevent race conditions in concurrent requests
	lockIndex := s.getLockIndex(userContext.ID, ruleID)
	s.locks[lockIndex].Lock()
	defer s.locks[lockIndex].Unlock()

	// Initialize reasons slice for decision
	reasons := []string{}

	// Filter attributes based on CMAB configuration
	filteredAttributes := s.filterAttributes(projectConfig, userContext, ruleID)
	region := s.getRegion(projectConfig, ruleID)

	// Check if we should ignore the cache
	if options != nil && hasOption(options, decide.IgnoreCMABCache) {
		reasons = append(reasons, "Ignoring CMAB cache as requested")
		decision, err := s.fetchDecision(ruleID, userContext.ID, filteredAttributes, region)
		if err != nil {
			return Decision{Reasons: reasons}, err
		}
		decision.Reasons = append(reasons, decision.Reasons...)
		return decision, nil
	}

	// Reset cache if requested
	if options != nil && hasOption(options, decide.ResetCMABCache) {
		s.cmabCache.Reset()
		reasons = append(reasons, "Reset CMAB cache as requested")
	}

	// Create cache key
	cacheKey := s.getCacheKey(userContext.ID, ruleID)

	// Invalidate user cache if requested
	if options != nil && hasOption(options, decide.InvalidateUserCMABCache) {
		s.cmabCache.Remove(cacheKey)
		reasons = append(reasons, "Invalidated user CMAB cache as requested")
	}

	// Generate attributes hash for cache validation
	attributesJSON, err := s.getAttributesJSON(filteredAttributes)
	if err != nil {
		reasons = append(reasons, fmt.Sprintf("Failed to serialize attributes: %v", err))
		return Decision{Reasons: reasons}, fmt.Errorf("failed to serialize attributes: %w", err)
	}
	hasher := murmur3.SeedNew32(1) // Use seed 1 for consistency
	_, err = hasher.Write([]byte(attributesJSON))
	if err != nil {
		reasons = append(reasons, fmt.Sprintf("Failed to hash attributes: %v", err))
		return Decision{Reasons: reasons}, fmt.Errorf("failed to hash attributes: %w", err)
	}
	attributesHash := strconv.FormatUint(uint64(hasher.Sum32()), 10)

	// Try to get from cache
	cachedValue := s.cmabCache.Lookup(cacheKey)
	if cachedValue != nil {
		// Need to type assert since Lookup returns interface{}
		if cacheVal, ok := cachedValue.(CacheValue); ok {
			// Check if attributes have changed
			if cacheVal.AttributesHash == attributesHash {
				s.logger.Debug(fmt.Sprintf("Returning cached CMAB decision for rule %s and user %s", ruleID, userContext.ID))
				reasons = append(reasons, "Returning cached CMAB decision")
				return Decision{
					VariationID: cacheVal.VariationID,
					CmabUUID:    cacheVal.CmabUUID,
					Reasons:     reasons,
				}, nil
			}

			// Attributes changed, remove from cache
			s.cmabCache.Remove(cacheKey)
			reasons = append(reasons, "Attributes changed, invalidating cache")
		}
	}

	// Fetch new decision
	decision, err := s.fetchDecision(ruleID, userContext.ID, filteredAttributes, region)
	if err != nil {
		// Append existing reasons and return the error as-is (already formatted correctly)
		decision.Reasons = append(reasons, decision.Reasons...)
		return decision, err
	}

	// Cache the decision
	cacheValue := CacheValue{
		AttributesHash: attributesHash,
		VariationID:    decision.VariationID,
		CmabUUID:       decision.CmabUUID,
	}

	s.cmabCache.Save(cacheKey, cacheValue)
	reasons = append(reasons, "Fetched new CMAB decision and cached it")
	decision.Reasons = append(reasons, decision.Reasons...)

	return decision, nil
}

// fetchDecision fetches a decision from the CMAB API
func (s *DefaultCmabService) fetchDecision(
	ruleID string,
	userID string,
	attributes map[string]interface{},
	region string,
) (Decision, error) {
	cmabUUID := uuid.New().String()
	reasons := []string{}

	s.logger.Debug(fmt.Sprintf("Fetching CMAB decision for rule %s and user %s", ruleID, userID))

	variationID, err := s.cmabClient.FetchDecision(ruleID, userID, attributes, cmabUUID, region)
	if err != nil {
		// Use the consistent error message format from errors.go
		reason := fmt.Sprintf(CmabFetchFailed, ruleID)
		reasons = append(reasons, reason)
		// Use same format for Go error - FSC compatibility takes precedence
		// Return the original error from s.cmabClient.FetchDecision()
		return Decision{Reasons: reasons}, err //nolint:ST1005 // Required exact format for FSC test compatibility
	}

	reasons = append(reasons, "Successfully fetched CMAB decision")
	return Decision{
		VariationID: variationID,
		CmabUUID:    cmabUUID,
		Reasons:     reasons,
	}, nil
}

// getRegion returns the datafile region for region-scoped CMAB experiments; default handling is left to the client.
func (s *DefaultCmabService) getRegion(projectConfig config.ProjectConfig, ruleID string) string {
	experiment, err := projectConfig.GetExperimentByID(ruleID)
	if err != nil || experiment.Cmab == nil || !experiment.Cmab.UseRegion {
		return ""
	}
	return projectConfig.GetRegion()
}

// filterAttributes filters user attributes based on CMAB configuration
func (s *DefaultCmabService) filterAttributes(
	projectConfig config.ProjectConfig,
	userContext entities.UserContext,
	ruleID string,
) map[string]interface{} {
	filteredAttributes := make(map[string]interface{})

	// Get experiment by ID directly using the interface method
	targetExperiment, err := projectConfig.GetExperimentByID(ruleID)
	if err != nil || targetExperiment.Cmab == nil {
		return filteredAttributes
	}

	// Get attribute IDs from CMAB configuration
	cmabAttributeIDs := targetExperiment.Cmab.AttributeIds

	// Filter attributes based on CMAB configuration
	for _, attributeID := range cmabAttributeIDs {
		// Get the attribute key for this ID
		attributeKey, err := projectConfig.GetAttributeKeyByID(attributeID)
		if err != nil {
			s.logger.Debug(fmt.Sprintf("Attribute with ID %s not found in project config: %v", attributeID, err))
			continue
		}

		if value, exists := userContext.Attributes[attributeKey]; exists {
			filteredAttributes[attributeID] = value
		}
	}

	return filteredAttributes
}

// getAttributesJSON serializes attributes to a JSON string
func (s *DefaultCmabService) getAttributesJSON(attributes map[string]interface{}) (string, error) {
	// Serialize to JSON - json.Marshal already sorts map keys alphabetically
	jsonBytes, err := json.Marshal(attributes)
	if err != nil {
		return "", err
	}

	return string(jsonBytes), nil
}

// getCacheKey generates a cache key for the user and rule
func (s *DefaultCmabService) getCacheKey(userID, ruleID string) string {
	// Include length of userID to avoid ambiguity when IDs contain the separator
	return fmt.Sprintf("%d:%s:%s", len(userID), userID, ruleID)
}

// hasOption checks if a specific CMAB option is set
func hasOption(options *decide.Options, option decide.OptimizelyDecideOptions) bool {
	if options == nil {
		return false
	}

	switch option {
	case decide.IgnoreCMABCache:
		return options.IgnoreCMABCache
	case decide.ResetCMABCache:
		return options.ResetCMABCache
	case decide.InvalidateUserCMABCache:
		return options.InvalidateUserCMABCache
	default:
		return false
	}
}
