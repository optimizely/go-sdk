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

// Package decision //
package decision

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/optimizely/go-sdk/v2/pkg/cache"
	"github.com/optimizely/go-sdk/v2/pkg/cmab"
	"github.com/optimizely/go-sdk/v2/pkg/decide"
	"github.com/optimizely/go-sdk/v2/pkg/decision/bucketer"
	"github.com/optimizely/go-sdk/v2/pkg/decision/evaluator"
	pkgReasons "github.com/optimizely/go-sdk/v2/pkg/decision/reasons"
	"github.com/optimizely/go-sdk/v2/pkg/entities"
	"github.com/optimizely/go-sdk/v2/pkg/logging"
)

// CmabDummyEntityID is the special entity ID used for CMAB traffic allocation
const CmabDummyEntityID = "$"

// ExperimentCmabService makes a decision using CMAB
type ExperimentCmabService struct {
	audienceTreeEvaluator evaluator.TreeEvaluator
	bucketer              bucketer.ExperimentBucketer
	cmabService           cmab.Service
	logger                logging.OptimizelyLogProducer
}

// NewExperimentCmabService creates a new instance of ExperimentCmabService with all dependencies initialized
func NewExperimentCmabService(sdkKey string, config *cmab.Config) *ExperimentCmabService {
	// If config is nil, use all defaults
	var cacheSize int
	var cacheTTL time.Duration
	var httpTimeout time.Duration
	var retryConfig *cmab.RetryConfig
	var customCache cache.CacheWithRemove
	var predictionEndpoint string

	if config == nil {
		// Use all defaults
		cacheSize = cmab.DefaultCacheSize
		cacheTTL = cmab.DefaultCacheTTL
		httpTimeout = cmab.DefaultHTTPTimeout
		retryConfig = &cmab.RetryConfig{
			MaxRetries:        cmab.DefaultMaxRetries,
			InitialBackoff:    cmab.DefaultInitialBackoff,
			MaxBackoff:        cmab.DefaultMaxBackoff,
			BackoffMultiplier: cmab.DefaultBackoffMultiplier,
		}
	} else {
		// Config is not nil, use defaults for zero values
		customCache = config.Cache

		cacheSize = config.CacheSize
		if cacheSize == 0 {
			cacheSize = cmab.DefaultCacheSize
		}

		cacheTTL = config.CacheTTL
		if cacheTTL == 0 {
			cacheTTL = cmab.DefaultCacheTTL
		}

		httpTimeout = config.HTTPTimeout
		if httpTimeout == 0 {
			httpTimeout = cmab.DefaultHTTPTimeout
		}

		predictionEndpoint = config.PredictionEndpointTemplate

		// Handle retry config
		if config.RetryConfig == nil {
			retryConfig = &cmab.RetryConfig{
				MaxRetries:        cmab.DefaultMaxRetries,
				InitialBackoff:    cmab.DefaultInitialBackoff,
				MaxBackoff:        cmab.DefaultMaxBackoff,
				BackoffMultiplier: cmab.DefaultBackoffMultiplier,
			}
		} else {
			retryConfig = config.RetryConfig
			// Apply defaults for zero values in provided RetryConfig
			if retryConfig.MaxRetries == 0 {
				retryConfig.MaxRetries = cmab.DefaultMaxRetries
			}
			if retryConfig.InitialBackoff == 0 {
				retryConfig.InitialBackoff = cmab.DefaultInitialBackoff
			}
			if retryConfig.MaxBackoff == 0 {
				retryConfig.MaxBackoff = cmab.DefaultMaxBackoff
			}
			if retryConfig.BackoffMultiplier == 0 {
				retryConfig.BackoffMultiplier = cmab.DefaultBackoffMultiplier
			}
		}
	}

	// Use custom cache if provided, otherwise create default LRU cache
	var cmabCache cache.CacheWithRemove
	if customCache != nil {
		cmabCache = customCache
	} else {
		cmabCache = cache.NewLRUCache(cacheSize, cacheTTL)
	}

	// Create HTTP client with config timeout
	httpClient := &http.Client{
		Timeout: httpTimeout,
	}

	// Create CMAB client options
	cmabClientOptions := cmab.ClientOptions{
		HTTPClient:                 httpClient,
		RetryConfig:                retryConfig,
		Logger:                     logging.GetLogger(sdkKey, "DefaultCmabClient"),
		PredictionEndpointTemplate: predictionEndpoint,
	}

	// Create CMAB client with adapter to match interface
	defaultCmabClient := cmab.NewDefaultCmabClient(cmabClientOptions)

	// Create CMAB service options
	cmabServiceOptions := cmab.ServiceOptions{
		CmabCache:  cmabCache,
		CmabClient: defaultCmabClient,
		Logger:     logging.GetLogger(sdkKey, "DefaultCmabService"),
	}

	// Create CMAB service
	cmabService := cmab.NewDefaultCmabService(cmabServiceOptions)

	// Create logger for this service
	logger := logging.GetLogger(sdkKey, "ExperimentCmabService")

	return &ExperimentCmabService{
		audienceTreeEvaluator: evaluator.NewMixedTreeEvaluator(logger),
		bucketer:              *bucketer.NewMurmurhashExperimentBucketer(logger, bucketer.DefaultHashSeed),
		cmabService:           cmabService,
		logger:                logger,
	}
}

// GetDecision returns a decision for the given experiment and user context
func (s *ExperimentCmabService) GetDecision(decisionContext ExperimentDecisionContext, userContext entities.UserContext, options *decide.Options) (decision ExperimentDecision, decisionReasons decide.DecisionReasons, err error) {
	decisionReasons = decide.NewDecisionReasons(options)
	experiment := decisionContext.Experiment
	projectConfig := decisionContext.ProjectConfig

	// Check if experiment is nil
	if experiment == nil {
		if options != nil && options.IncludeReasons {
			decisionReasons.AddInfo("experiment is nil")
		}
		return decision, decisionReasons, nil
	}

	if !isCmab(*experiment) {
		return decision, decisionReasons, nil
	}

	// Check if CMAB service is available
	if s.cmabService == nil {
		message := "CMAB service is not available"
		decisionReasons.AddInfo(message)
		return decision, decisionReasons, errors.New(message)
	}

	// Audience evaluation using common function
	inAudience, audienceReasons := evaluator.CheckIfUserInAudience(experiment, userContext, projectConfig, s.audienceTreeEvaluator, options, s.logger)
	decisionReasons.Append(audienceReasons)

	if !inAudience {
		logMessage := decisionReasons.AddInfo("User %s not in audience for CMAB experiment %s", userContext.ID, experiment.Key)
		s.logger.Debug(logMessage)
		decision.Reason = pkgReasons.FailedAudienceTargeting
		return decision, decisionReasons, nil
	}

	if region, unsupported := unsupportedCmabRegion(decisionContext); unsupported {
		logMessage := decisionReasons.AddInfo(cmab.CmabRegionNotSupported, region, experiment.Key)
		s.logger.Error(logMessage, nil)
		return decision, decisionReasons, nil
	}

	// Traffic allocation check with CMAB-specific traffic allocation
	var group entities.Group
	if experiment.GroupID != "" {
		group, _ = projectConfig.GetGroupByID(experiment.GroupID)
	}

	bucketingID := s.getBucketingID(userContext, experiment.Key, decisionReasons)

	updatedExperiment := s.createCmabExperiment(experiment)

	// Check if user is in experiment traffic allocation using new bucketer method
	entityID, reason, err := s.bucketer.BucketToEntityID(bucketingID, updatedExperiment, group)
	if err != nil {
		return decision, decisionReasons, err
	}

	if entityID != CmabDummyEntityID {
		logMessage := decisionReasons.AddInfo("User %s not in CMAB experiment %s due to traffic allocation", userContext.ID, experiment.Key)
		s.logger.Debug(logMessage)
		decision.Reason = reason
		return decision, decisionReasons, nil
	}

	// User passed audience and traffic allocation - now use CMAB service
	// Get CMAB decision
	cmabDecision, err := s.cmabService.GetDecision(projectConfig, userContext, experiment.ID, options)
	if err != nil {
		// Add FSC-compatible error message to decision reasons using the constant
		fscErrorMessage := fmt.Sprintf(cmab.CmabFetchFailed, experiment.Key)
		decisionReasons.AddInfo(fscErrorMessage)

		// For FSC compatibility, return an error with the expected message format
		// but log the original error for debugging
		s.logger.Debug(fmt.Sprintf("CMAB service error for experiment %s: %v", experiment.Key, err))

		// Create FSC-compatible error using local variable to isolate linter issue
		// This FetchFailedError is uded for compatibility with FSC test that requires uppercase string
		return decision, decisionReasons, cmab.FetchFailedError(experiment.Key)
	}

	// Find variation by ID
	for _, variation := range experiment.Variations {
		if variation.ID != cmabDecision.VariationID {
			continue
		}

		// Create a copy of the variation to avoid memory aliasing
		variationCopy := variation
		decision.Variation = &variationCopy
		decision.Reason = pkgReasons.CmabVariationAssigned

		// Store CMAB UUID in the decision
		if cmabDecision.CmabUUID != "" {
			cmabUUIDCopy := cmabDecision.CmabUUID
			decision.CmabUUID = &cmabUUIDCopy
		}

		message := fmt.Sprintf("User bucketed into variation %s by CMAB service", variation.Key)
		decisionReasons.AddInfo(message)
		return decision, decisionReasons, nil
	}

	// If we get here, the variation ID returned by CMAB service was not found
	message := fmt.Sprintf("variation with ID %s not found in experiment %s", cmabDecision.VariationID, experiment.ID)
	decisionReasons.AddInfo(message)
	return decision, decisionReasons, fmt.Errorf("variation with ID %s not found in experiment %s", cmabDecision.VariationID, experiment.ID)
}

func (s *ExperimentCmabService) getBucketingID(
	userContext entities.UserContext,
	experimentKey string,
	decisionReasons decide.DecisionReasons,
) string {
	bucketingID, err := userContext.GetBucketingID()
	if err != nil {
		errorMessage := decisionReasons.AddInfo("Error computing bucketing ID for CMAB experiment %s: %s", experimentKey, err.Error())
		s.logger.Debug(errorMessage)
	}

	if bucketingID != userContext.ID {
		s.logger.Debug(fmt.Sprintf("Using bucketing ID: %s for user %s in CMAB experiment", bucketingID, userContext.ID))
	}
	return bucketingID
}

func (s *ExperimentCmabService) createCmabExperiment(experiment *entities.Experiment) entities.Experiment {
	// Guard: This method should only be called for CMAB experiments
	if experiment.Cmab == nil {
		// Return the experiment unchanged - this shouldn't happen in normal flow
		return *experiment
	}

	// Create a proper deep copy for CMAB experiments
	updatedExperiment := *experiment
	updatedExperiment.TrafficAllocation = []entities.Range{
		{
			EntityID:   CmabDummyEntityID,                 // Use special dummy ID like JavaScript
			EndOfRange: experiment.Cmab.TrafficAllocation, // Use CMAB traffic allocation from config
		},
	}

	// Deep copy the Cmab pointer if it exists
	if experiment.Cmab != nil {
		cmabCopy := *experiment.Cmab
		updatedExperiment.Cmab = &cmabCopy
	}

	// Deep copy the AudienceConditionTree pointer if it exists
	if experiment.AudienceConditionTree != nil {
		treeCopy := *experiment.AudienceConditionTree
		updatedExperiment.AudienceConditionTree = &treeCopy
	}

	// Deep copy the Variations map
	if len(experiment.Variations) > 0 {
		updatedExperiment.Variations = make(map[string]entities.Variation)
		for k, v := range experiment.Variations {
			updatedExperiment.Variations[k] = v
		}
	}

	// Deep copy the VariationKeyToIDMap if it exists
	if len(experiment.VariationKeyToIDMap) > 0 {
		updatedExperiment.VariationKeyToIDMap = make(map[string]string)
		for k, v := range experiment.VariationKeyToIDMap {
			updatedExperiment.VariationKeyToIDMap[k] = v
		}
	}

	// Deep copy the Whitelist map if it exists
	if len(experiment.Whitelist) > 0 {
		updatedExperiment.Whitelist = make(map[string]string)
		for k, v := range experiment.Whitelist {
			updatedExperiment.Whitelist[k] = v
		}
	}

	// Deep copy slices
	if len(experiment.AudienceIds) > 0 {
		updatedExperiment.AudienceIds = make([]string, len(experiment.AudienceIds))
		copy(updatedExperiment.AudienceIds, experiment.AudienceIds)
	}

	return updatedExperiment
}

// isCmab is a helper method to check if an experiment is a CMAB experiment
func isCmab(experiment entities.Experiment) bool {
	return experiment.Cmab != nil
}

func unsupportedCmabRegion(decisionContext ExperimentDecisionContext) (string, bool) {
	experiment := decisionContext.Experiment
	if experiment == nil || experiment.Cmab == nil || !experiment.Cmab.UseRegion {
		return "", false
	}
	region := decisionContext.ProjectConfig.GetRegion()
	return region, region != "" && !cmab.IsSupportedRegion(region)
}
