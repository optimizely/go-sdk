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

package decision

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/optimizely/go-sdk/v2/pkg/cmab"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/optimizely/go-sdk/v2/pkg/cache"
	"github.com/optimizely/go-sdk/v2/pkg/config"
	"github.com/optimizely/go-sdk/v2/pkg/config/datafileprojectconfig"
	"github.com/optimizely/go-sdk/v2/pkg/decide"
	"github.com/optimizely/go-sdk/v2/pkg/decision/evaluator"
	"github.com/optimizely/go-sdk/v2/pkg/decision/reasons"
	"github.com/optimizely/go-sdk/v2/pkg/entities"
	"github.com/optimizely/go-sdk/v2/pkg/logging"
)

// Mock types - MUST be at package level, not inside functions
type MockCmabService struct {
	mock.Mock
}

func (m *MockCmabService) GetDecision(projectConfig config.ProjectConfig, userContext entities.UserContext, ruleID string, options *decide.Options) (cmab.Decision, error) {
	args := m.Called(projectConfig, userContext, ruleID, options)
	return args.Get(0).(cmab.Decision), args.Error(1)
}

type MockExperimentBucketer struct {
	mock.Mock
}

func (m *MockExperimentBucketer) Bucket(bucketingID string, experiment entities.Experiment, group entities.Group) (*entities.Variation, reasons.Reason, error) {
	args := m.Called(bucketingID, experiment, group)

	var variation *entities.Variation
	if args.Get(0) != nil {
		variation = args.Get(0).(*entities.Variation)
	}

	return variation, args.Get(1).(reasons.Reason), args.Error(2)
}

// Add the new method to satisfy the ExperimentBucketer interface
func (m *MockExperimentBucketer) BucketToEntityID(bucketingID string, experiment entities.Experiment, group entities.Group) (string, reasons.Reason, error) {
	args := m.Called(bucketingID, experiment, group)
	return args.String(0), args.Get(1).(reasons.Reason), args.Error(2)
}

type ExperimentCmabTestSuite struct {
	suite.Suite
	mockCmabService        *MockCmabService
	mockProjectConfig      *mockProjectConfig
	mockExperimentBucketer *MockExperimentBucketer
	experimentCmabService  *ExperimentCmabService
	testUserContext        entities.UserContext
	options                *decide.Options
	logger                 logging.OptimizelyLogProducer
	cmabExperiment         entities.Experiment
	nonCmabExperiment      entities.Experiment
}

func (s *ExperimentCmabTestSuite) SetupTest() {
	s.mockCmabService = new(MockCmabService)
	s.mockExperimentBucketer = new(MockExperimentBucketer)
	s.mockProjectConfig = new(mockProjectConfig)
	s.logger = logging.GetLogger("test_sdk_key", "ExperimentCmabService")
	s.options = &decide.Options{
		IncludeReasons: true,
	}

	// Create service with real dependencies first
	s.experimentCmabService = NewExperimentCmabService("test_sdk_key", nil)

	// inject the mocks
	s.experimentCmabService.bucketer = s.mockExperimentBucketer
	s.experimentCmabService.cmabService = s.mockCmabService

	// Initialize the audience tree evaluator w logger
	s.experimentCmabService.audienceTreeEvaluator = evaluator.NewMixedTreeEvaluator(s.logger)

	// Setup test user context
	s.testUserContext = entities.UserContext{
		ID: "test_user_1",
		Attributes: map[string]interface{}{
			"attr1": "value1",
		},
	}

	// Setup CMAB experiment
	s.cmabExperiment = entities.Experiment{
		ID:  "cmab_exp_1",
		Key: "cmab_experiment",
		Cmab: &entities.Cmab{
			AttributeIds: []string{"attr1", "attr2"},
		},
		Variations: map[string]entities.Variation{
			"var1": {
				ID:  "var1",
				Key: "variation_1",
			},
			"var2": {
				ID:  "var2",
				Key: "variation_2",
			},
		},
	}

	// Setup non-CMAB experiment
	s.nonCmabExperiment = entities.Experiment{
		ID:  "non_cmab_exp_1",
		Key: "non_cmab_experiment",
		Variations: map[string]entities.Variation{
			"var1": {
				ID:  "var1",
				Key: "variation_1",
			},
			"var2": {
				ID:  "var2",
				Key: "variation_2",
			},
		},
	}
}

func (s *ExperimentCmabTestSuite) TestIsCmab() {
	// Test with CMAB experiment
	s.True(isCmab(s.cmabExperiment))

	// Test with non-CMAB experiment
	s.False(isCmab(s.nonCmabExperiment))
}

func (s *ExperimentCmabTestSuite) TestGetDecisionSuccess() {
	// Create decision context with CMAB experiment
	decisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Mock bucketer to return CMAB dummy entity ID (so traffic allocation passes)
	s.mockExperimentBucketer.On("BucketToEntityID", mock.Anything, mock.Anything, mock.Anything).
		Return(CmabDummyEntityID, reasons.BucketedIntoVariation, nil)

	// Setup mock CMAB service (only once!)
	s.mockCmabService.On("GetDecision", s.mockProjectConfig, s.testUserContext, "cmab_exp_1", s.options).
		Return(cmab.Decision{VariationID: "var1"}, nil)

	// Create CMAB service with mocked dependencies
	cmabService := &ExperimentCmabService{
		bucketer:    s.mockExperimentBucketer,
		cmabService: s.mockCmabService,
		logger:      s.logger,
	}

	// Get decision
	decision, decisionReasons, err := cmabService.GetDecision(decisionContext, s.testUserContext, s.options)

	// Verify results
	s.NotNil(decision.Variation)
	s.Equal("var1", decision.Variation.ID)
	s.Equal("variation_1", decision.Variation.Key)
	s.Equal(reasons.CmabVariationAssigned, decision.Reason)
	s.NoError(err)

	// Check for the message in the reasons
	report := decisionReasons.ToReport()
	s.NotEmpty(report, "Decision reasons report should not be empty")
	found := false
	for _, msg := range report {
		if msg == "User bucketed into variation variation_1 by CMAB service" {
			found = true
			break
		}
	}
	s.True(found, "Expected message not found in decision reasons")

	// Verify mock expectations
	s.mockCmabService.AssertExpectations(s.T())
	s.mockExperimentBucketer.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestGetDecisionWithNilExperiment() {
	// Test that nil experiment returns empty decision with appropriate reason
	testUserContext := entities.UserContext{
		ID: "test_user_1",
	}

	testDecisionContext := ExperimentDecisionContext{
		Experiment:    nil,
		ProjectConfig: s.mockProjectConfig,
	}

	// Create options with reasons enabled
	options := &decide.Options{
		IncludeReasons: true,
	}

	// Create CMAB service with mocked dependencies
	cmabService := &ExperimentCmabService{
		bucketer:    s.mockExperimentBucketer,
		cmabService: s.mockCmabService,
		logger:      s.logger,
	}

	decision, decisionReasons, err := cmabService.GetDecision(testDecisionContext, testUserContext, options)

	// Should NOT return an error for nil experiment (based on your implementation)
	s.NoError(err)
	s.Equal(ExperimentDecision{}, decision)

	// Check that reasons are populated
	s.NotEmpty(decisionReasons.ToReport())

	// Check for specific reason message
	reasonsReport := decisionReasons.ToReport()
	expectedMessage := "experiment is nil"
	found := false
	for _, msg := range reasonsReport {
		if strings.Contains(msg, expectedMessage) {
			found = true
			break
		}
	}
	s.True(found, "Expected message not found in decision reasons")
}

func (s *ExperimentCmabTestSuite) TestGetDecisionWithNonCmabExperiment() {
	// Test that non-CMAB experiment returns empty decision
	testDecisionContext := ExperimentDecisionContext{
		Experiment:    &s.nonCmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	decision, _, err := s.experimentCmabService.GetDecision(testDecisionContext, s.testUserContext, s.options)
	s.NoError(err)
	s.Equal(ExperimentDecision{}, decision)

	// Since we're not adding reasons for non-CMAB experiments to avoid breaking other tests,
	// we'll just check that the decision is empty and there's no error
	s.Empty(decision)
	s.NoError(err)
}

func (s *ExperimentCmabTestSuite) TestGetDecisionWithNilCmabService() {
	// Create decision context with CMAB experiment
	decisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Create CMAB service with EXPLICITLY nil CMAB service
	cmabService := &ExperimentCmabService{
		audienceTreeEvaluator: evaluator.NewMixedTreeEvaluator(s.logger),
		bucketer:              s.mockExperimentBucketer,
		cmabService:           nil, // ← Explicitly set to nil
		logger:                s.logger,
	}

	// Get decision
	decision, decisionReasons, err := cmabService.GetDecision(decisionContext, s.testUserContext, s.options)

	// Now it should hit the nil check and return an error
	s.Nil(decision.Variation)
	s.Error(err)
	s.Equal("CMAB service is not available", err.Error())

	// Check for the message in the reasons
	report := decisionReasons.ToReport()
	s.NotEmpty(report, "Decision reasons report should not be empty")
	found := false
	for _, msg := range report {
		if msg == "CMAB service is not available" {
			found = true
			break
		}
	}
	s.True(found, "Expected message not found in decision reasons")
}

func (s *ExperimentCmabTestSuite) TestGetDecisionWithCmabServiceError() {
	testDecisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Mock bucketer to return CMAB dummy entity ID (traffic allocation passes)
	s.mockExperimentBucketer.On("BucketToEntityID", "test_user_1", mock.AnythingOfType("entities.Experiment"), entities.Group{}).
		Return(CmabDummyEntityID, reasons.BucketedIntoVariation, nil)

	// Mock CMAB service to return error with the exact format expected
	expectedError := errors.New("Failed to fetch CMAB data for experiment cmab_exp_1.")
	s.mockCmabService.On("GetDecision", s.mockProjectConfig, s.testUserContext, "cmab_exp_1", s.options).
		Return(cmab.Decision{}, expectedError)

	// Create CMAB service with mocked dependencies
	cmabService := &ExperimentCmabService{
		bucketer:    s.mockExperimentBucketer,
		cmabService: s.mockCmabService,
		logger:      s.logger,
	}

	decision, _, err := cmabService.GetDecision(testDecisionContext, s.testUserContext, s.options)

	// Should return the CMAB service error with exact format - updated to match new format
	s.Error(err)
	s.Contains(err.Error(), "Failed to fetch CMAB data for experiment") // Updated from "failed" to "Failed"
	s.Nil(decision.Variation)                                           // No variation when error occurs

	s.mockExperimentBucketer.AssertExpectations(s.T())
	s.mockCmabService.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestGetDecisionWithInvalidVariationID() {
	testDecisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment, // Use s.cmabExperiment from setup
		ProjectConfig: s.mockProjectConfig,
	}

	// Mock bucketer to return CMAB dummy entity ID (traffic allocation passes)
	s.mockExperimentBucketer.On("BucketToEntityID", "test_user_1", mock.AnythingOfType("entities.Experiment"), entities.Group{}).
		Return(CmabDummyEntityID, reasons.BucketedIntoVariation, nil)

	// Mock CMAB service to return invalid variation ID
	invalidCmabDecision := cmab.Decision{
		VariationID: "invalid_variation_id",
		CmabUUID:    "test-uuid-123",
	}
	s.mockCmabService.On("GetDecision", s.mockProjectConfig, s.testUserContext, "cmab_exp_1", s.options).
		Return(invalidCmabDecision, nil)

	// Create CMAB service with mocked dependencies (same pattern as TestGetDecisionSuccess)
	cmabService := &ExperimentCmabService{
		bucketer:    s.mockExperimentBucketer,
		cmabService: s.mockCmabService,
		logger:      s.logger,
	}

	decision, _, err := cmabService.GetDecision(testDecisionContext, s.testUserContext, s.options)

	// Should return error for invalid variation ID
	s.Error(err)
	s.Contains(err.Error(), "variation with ID invalid_variation_id not found in experiment cmab_exp_1")
	s.Nil(decision.Variation) // No variation when error occurs

	s.mockExperimentBucketer.AssertExpectations(s.T())
	s.mockCmabService.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestGetDecisionCmabExperimentUserNotBucketed() {
	testDecisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Mock bucketer - expect the MODIFIED experiment with traffic allocation
	s.mockExperimentBucketer.On("BucketToEntityID",
		s.testUserContext.ID, // User ID
		mock.MatchedBy(func(exp entities.Experiment) bool {
			// Check that it's our experiment with the modified traffic allocation
			return exp.ID == "cmab_exp_1" &&
				exp.Key == "cmab_experiment" &&
				len(exp.TrafficAllocation) == 1 &&
				exp.TrafficAllocation[0].EntityID == CmabDummyEntityID
		}),
		entities.Group{}, // Empty group
	).Return("different_entity_id", reasons.NotBucketedIntoVariation, nil) // Return something != CmabDummyEntityID

	decision, _, err := s.experimentCmabService.GetDecision(testDecisionContext, s.testUserContext, s.options)

	// Rest of your assertions...
	s.NoError(err)
	s.Equal(reasons.NotBucketedIntoVariation, decision.Reason)
	s.Nil(decision.Variation)
	s.Nil(decision.CmabUUID)

	s.mockExperimentBucketer.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestGetDecisionCmabExperimentAudienceConditionNotMet() {
	// Create experiment with audience that will actually fail
	cmabExperimentWithAudience := entities.Experiment{
		ID:  "cmab_exp_with_audience",
		Key: "cmab_experiment_with_audience",
		Cmab: &entities.Cmab{
			AttributeIds:      []string{"attr1", "attr2"},
			TrafficAllocation: 10000,
		},
		AudienceIds: []string{"audience_1"},
		// CORRECT AudienceConditionTree structure:
		AudienceConditionTree: &entities.TreeNode{
			Operator: "or",
			Nodes: []*entities.TreeNode{
				{
					Item: "audience_1", // Reference the audience ID
				},
			},
		},
		Variations: map[string]entities.Variation{
			"var1": {ID: "var1", Key: "variation_1"},
		},
		TrafficAllocation: []entities.Range{
			{EntityID: "$", EndOfRange: 10000},
		},
	}

	// User that will NOT match the audience
	userContextNoAudience := entities.UserContext{
		ID: "test_user_no_audience",
		Attributes: map[string]interface{}{
			"country": "US", // This won't match our audience condition
		},
	}

	// Create audience with condition tree that requires Canada
	audienceMap := map[string]entities.Audience{
		"audience_1": {
			ID:   "audience_1",
			Name: "Test Audience",
			ConditionTree: &entities.TreeNode{
				Operator: "or",
				Nodes: []*entities.TreeNode{
					{
						Item: entities.Condition{
							Type:  "custom_attribute",
							Match: "exact",
							Name:  "country",
							Value: "Canada",
						},
					},
				},
			},
		},
	}
	s.mockProjectConfig.On("GetAudienceMap").Return(audienceMap)

	// This mock should NOT be called if audience fails
	s.mockExperimentBucketer.On("BucketToEntityID", mock.Anything, mock.Anything, mock.Anything).Return("", reasons.NotBucketedIntoVariation, nil).Maybe()

	testDecisionContext := ExperimentDecisionContext{
		Experiment:    &cmabExperimentWithAudience,
		ProjectConfig: s.mockProjectConfig,
	}

	decision, _, err := s.experimentCmabService.GetDecision(testDecisionContext, userContextNoAudience, s.options)

	s.NoError(err)
	s.Equal(reasons.FailedAudienceTargeting, decision.Reason)
	s.Nil(decision.Variation)

	s.mockProjectConfig.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestCreateCmabExperiment() {
	// Test with nil Cmab pointer - should hit the nil check lines
	experiment := &entities.Experiment{
		ID:   "test-exp",
		Key:  "test-key",
		Cmab: nil, // This is what we want to test
		TrafficAllocation: []entities.Range{
			{
				EntityID:   "entity_id_placeholder",
				EndOfRange: 5000,
			},
		},
		Variations:  make(map[string]entities.Variation),
		AudienceIds: []string{},
	}

	result := s.experimentCmabService.createCmabExperiment(experiment)
	s.NotNil(result) // Just make sure it doesn't panic

	// Test with populated experiment to hit all deep copy paths
	experiment.Cmab = &entities.Cmab{TrafficAllocation: 8000}
	experiment.AudienceConditionTree = &entities.TreeNode{}
	experiment.Variations = map[string]entities.Variation{"var1": {}}
	experiment.AudienceIds = []string{"aud1"}

	result = s.experimentCmabService.createCmabExperiment(experiment)
	s.NotNil(result)
}

func (s *ExperimentCmabTestSuite) TestGetDecisionUserNotInAudience() {
	// This should hit lines 129-131 and 139-141
	cmabExperimentWithFailingAudience := entities.Experiment{
		ID:  "cmab_exp_failing_audience",
		Key: "cmab_experiment_failing",
		Cmab: &entities.Cmab{
			AttributeIds:      []string{"attr1"},
			TrafficAllocation: 10000,
		},
		AudienceIds: []string{"impossible_audience"},
		AudienceConditionTree: &entities.TreeNode{
			Operator: "or",
			Nodes: []*entities.TreeNode{
				{Item: "impossible_audience"},
			},
		},
		Variations: map[string]entities.Variation{
			"var1": {ID: "var1", Key: "variation_1"},
		},
	}

	// Mock audience that will never match
	audienceMap := map[string]entities.Audience{
		"impossible_audience": {
			ID: "impossible_audience",
			ConditionTree: &entities.TreeNode{
				Operator: "or",
				Nodes: []*entities.TreeNode{
					{
						Item: entities.Condition{
							Type:  "custom_attribute",
							Match: "exact",
							Name:  "impossible_attr",
							Value: "impossible_value",
						},
					},
				},
			},
		},
	}
	s.mockProjectConfig.On("GetAudienceMap").Return(audienceMap)

	decisionContext := ExperimentDecisionContext{
		Experiment:    &cmabExperimentWithFailingAudience,
		ProjectConfig: s.mockProjectConfig,
	}

	decision, _, err := s.experimentCmabService.GetDecision(decisionContext, s.testUserContext, s.options)

	s.NoError(err)
	s.Equal(reasons.FailedAudienceTargeting, decision.Reason)
	s.Nil(decision.Variation)
}

func (s *ExperimentCmabTestSuite) TestGetDecisionBucketingError() {
	// Test bucketing ID error (lines 134-137)
	decisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Mock bucketer to return an error
	s.mockExperimentBucketer.On("BucketToEntityID",
		s.testUserContext.ID,
		mock.AnythingOfType("entities.Experiment"),
		entities.Group{},
	).Return("", reasons.NotBucketedIntoVariation, errors.New("bucketing failed"))

	decision, _, err := s.experimentCmabService.GetDecision(decisionContext, s.testUserContext, s.options)

	s.Error(err)
	s.Contains(err.Error(), "bucketing failed")
	s.Nil(decision.Variation)

	s.mockExperimentBucketer.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestGetDecisionTrafficAllocationError() {
	// Test traffic allocation error (lines 147-149)
	decisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Mock bucketer to return empty string (traffic allocation failure)
	s.mockExperimentBucketer.On("BucketToEntityID",
		s.testUserContext.ID,
		mock.AnythingOfType("entities.Experiment"),
		entities.Group{},
	).Return("", reasons.NotBucketedIntoVariation, nil) // No error, but empty result

	decision, _, err := s.experimentCmabService.GetDecision(decisionContext, s.testUserContext, s.options)

	s.NoError(err) // Should not error, just not bucketed
	s.Equal(reasons.NotBucketedIntoVariation, decision.Reason)
	s.Nil(decision.Variation)

	s.mockExperimentBucketer.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) TestCreateCmabExperimentDeepCopy() {
	// Test all the deep copy branches with comprehensive data
	experiment := &entities.Experiment{
		ID:   "test-exp",
		Key:  "test-key",
		Cmab: &entities.Cmab{TrafficAllocation: 8000},

		// Test AudienceConditionTree copy (lines ~220)
		AudienceConditionTree: &entities.TreeNode{
			Operator: "or",
			Nodes:    []*entities.TreeNode{{Item: "test"}},
		},

		// Test Variations map copy (lines ~225)
		Variations: map[string]entities.Variation{
			"var1": {ID: "var1", Key: "variation_1"},
			"var2": {ID: "var2", Key: "variation_2"},
		},

		// Test VariationKeyToIDMap copy (lines ~232)
		VariationKeyToIDMap: map[string]string{
			"variation_1": "var1",
			"variation_2": "var2",
		},

		// Test Whitelist map copy (lines ~238)
		Whitelist: map[string]string{
			"user1": "var1",
			"user2": "var2",
		},

		// Test AudienceIds slice copy (lines ~244)
		AudienceIds: []string{"aud1", "aud2"},
	}

	result := s.experimentCmabService.createCmabExperiment(experiment)

	// Verify the method ran and returned something
	s.NotNil(result)

	// Check that traffic allocation was modified (this is the main purpose)
	s.Equal(1, len(result.TrafficAllocation))
	s.Equal(CmabDummyEntityID, result.TrafficAllocation[0].EntityID)
	s.Equal(8000, result.TrafficAllocation[0].EndOfRange)

	// Verify deep copies were made (content should be same, but separate objects)
	s.Equal(experiment.AudienceConditionTree.Operator, result.AudienceConditionTree.Operator)
	s.Equal(len(experiment.Variations), len(result.Variations))
	s.Equal(len(experiment.VariationKeyToIDMap), len(result.VariationKeyToIDMap))
	s.Equal(len(experiment.Whitelist), len(result.Whitelist))
	s.Equal(len(experiment.AudienceIds), len(result.AudienceIds))

	// Verify content is preserved (FIX: Check the actual values!)
	s.Equal("var1", result.VariationKeyToIDMap["variation_1"]) // ← Fixed!
	s.Equal("var1", result.Whitelist["user1"])
	s.Equal("aud1", result.AudienceIds[0])
}

func (s *ExperimentCmabTestSuite) TestCreateCmabExperimentEmptyFields() {
	// Test with empty/nil fields to hit the negative branches
	experiment := &entities.Experiment{
		ID:   "test-exp",
		Key:  "test-key",
		Cmab: &entities.Cmab{TrafficAllocation: 5000},

		// All these should be empty/nil to test the negative branches
		AudienceConditionTree: nil,
		Variations:            nil,
		VariationKeyToIDMap:   nil,
		Whitelist:             nil,
		AudienceIds:           nil,
	}

	result := s.experimentCmabService.createCmabExperiment(experiment)

	// Should still work and create traffic allocation
	s.Equal(1, len(result.TrafficAllocation))
	s.Equal(CmabDummyEntityID, result.TrafficAllocation[0].EntityID)
	s.Equal(5000, result.TrafficAllocation[0].EndOfRange)
}

func (s *ExperimentCmabTestSuite) TestGetDecisionWithCmabUUID() {
	// Create decision context with CMAB experiment
	decisionContext := ExperimentDecisionContext{
		Experiment:    &s.cmabExperiment,
		ProjectConfig: s.mockProjectConfig,
	}

	// Expected UUID that should be propagated
	expectedUUID := "test-uuid-12345"

	// Mock bucketer to return CMAB dummy entity ID (so traffic allocation passes)
	s.mockExperimentBucketer.On("BucketToEntityID", mock.Anything, mock.AnythingOfType("entities.Experiment"), mock.Anything).
		Return(CmabDummyEntityID, reasons.BucketedIntoVariation, nil)

	// Setup mock CMAB service to return a decision with UUID
	cmabDecision := cmab.Decision{
		VariationID: "var1", // This matches an existing variation in s.cmabExperiment
		CmabUUID:    expectedUUID,
	}
	s.mockCmabService.On("GetDecision", s.mockProjectConfig, s.testUserContext, "cmab_exp_1", s.options).
		Return(cmabDecision, nil)

	// Get decision
	decision, decisionReasons, err := s.experimentCmabService.GetDecision(decisionContext, s.testUserContext, s.options)

	// Verify basic results
	s.NoError(err, "Should not return an error")
	s.NotNil(decision.Variation, "Should return a variation")
	s.Equal("var1", decision.Variation.ID, "Should return the correct variation ID")
	s.Equal(reasons.CmabVariationAssigned, decision.Reason, "Should have the correct reason")

	// Verify CMAB UUID was captured
	s.NotNil(decision.CmabUUID, "CMAB UUID should not be nil")
	s.Equal(expectedUUID, *decision.CmabUUID, "CMAB UUID should match the expected value")

	// Check for the message in the reasons
	report := decisionReasons.ToReport()
	s.NotEmpty(report, "Decision reasons report should not be empty")
	messageFound := false
	for _, msg := range report {
		if strings.Contains(msg, "User bucketed into variation") {
			messageFound = true
			break
		}
	}
	s.True(messageFound, "Expected bucketing message not found in decision reasons")

	// Verify mock expectations
	s.mockCmabService.AssertExpectations(s.T())
	s.mockExperimentBucketer.AssertExpectations(s.T())
}

func (s *ExperimentCmabTestSuite) regionCmabExperiment(useRegion bool) entities.Experiment {
	experiment := s.cmabExperiment
	experiment.Cmab = &entities.Cmab{AttributeIds: []string{"attr1", "attr2"}, UseRegion: useRegion}
	return experiment
}

func (s *ExperimentCmabTestSuite) assertNoRegionNotSupportedReason(decisionReasons decide.DecisionReasons) {
	for _, reason := range decisionReasons.ToReport() {
		s.NotContains(reason, "is not supported for cmab experiment")
	}
}

func (s *ExperimentCmabTestSuite) TestGetDecisionSkipsCmabForUnsupportedRegion() {
	for _, region := range []string{"AP", "ap", "JP"} {
		s.Run(region, func() {
			experiment := s.regionCmabExperiment(true)
			projectConfig := new(mockProjectConfig)
			projectConfig.On("GetRegion").Return(region)
			experimentBucketer := new(MockExperimentBucketer)
			cmabService := new(MockCmabService)
			expectedMessage := fmt.Sprintf("Region %s is not supported for cmab experiment cmab_experiment.", region)
			logger := new(MockLogger)
			logger.On("Debug", mock.Anything).Maybe()
			logger.On("Error", expectedMessage, nil).Once()
			service := &ExperimentCmabService{bucketer: experimentBucketer, cmabService: cmabService, logger: logger}

			decision, decisionReasons, err := service.GetDecision(
				ExperimentDecisionContext{Experiment: &experiment, ProjectConfig: projectConfig}, s.testUserContext, s.options)

			s.NoError(err)
			s.Nil(decision.Variation)
			s.Nil(decision.CmabUUID)
			s.Contains(decisionReasons.ToReport(), expectedMessage)
			logger.AssertExpectations(s.T())
			experimentBucketer.AssertNotCalled(s.T(), "BucketToEntityID", mock.Anything, mock.Anything, mock.Anything)
			cmabService.AssertNotCalled(s.T(), "GetDecision", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func (s *ExperimentCmabTestSuite) TestGetDecisionCallsCmabForServableRegion() {
	testCases := []struct {
		name      string
		useRegion bool
		region    string
	}{
		{name: "region cmab in US", useRegion: true, region: "US"},
		{name: "region cmab in lowercase us", useRegion: true, region: "us"},
		{name: "region cmab in EU", useRegion: true, region: "EU"},
		{name: "region cmab in lowercase eu", useRegion: true, region: "eu"},
		{name: "region cmab with empty region", useRegion: true, region: ""},
		{name: "cmab ignores unsupported project region", useRegion: false, region: "AP"},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			experiment := s.regionCmabExperiment(tc.useRegion)
			projectConfig := new(mockProjectConfig)
			projectConfig.On("GetRegion").Return(tc.region).Maybe()
			experimentBucketer := new(MockExperimentBucketer)
			experimentBucketer.On("BucketToEntityID", mock.Anything, mock.Anything, mock.Anything).
				Return(CmabDummyEntityID, reasons.BucketedIntoVariation, nil)
			cmabService := new(MockCmabService)
			cmabService.On("GetDecision", projectConfig, s.testUserContext, "cmab_exp_1", s.options).
				Return(cmab.Decision{VariationID: "var1"}, nil)
			service := &ExperimentCmabService{bucketer: experimentBucketer, cmabService: cmabService, logger: s.logger}

			decision, decisionReasons, err := service.GetDecision(
				ExperimentDecisionContext{Experiment: &experiment, ProjectConfig: projectConfig}, s.testUserContext, s.options)

			s.NoError(err)
			s.Require().NotNil(decision.Variation)
			s.Equal("var1", decision.Variation.ID)
			s.assertNoRegionNotSupportedReason(decisionReasons)
			cmabService.AssertExpectations(s.T())
			if !tc.useRegion {
				projectConfig.AssertNotCalled(s.T(), "GetRegion")
			}
		})
	}
}

func (s *ExperimentCmabTestSuite) TestGetDecisionEvaluatesAudienceBeforeRegion() {
	experiment := s.regionCmabExperiment(true)
	experiment.AudienceIds = []string{"audience_1"}
	experiment.AudienceConditionTree = &entities.TreeNode{Operator: "or", Nodes: []*entities.TreeNode{{Item: "audience_1"}}}
	s.mockProjectConfig.On("GetAudienceMap").Return(map[string]entities.Audience{
		"audience_1": {
			ID: "audience_1",
			ConditionTree: &entities.TreeNode{Operator: "or", Nodes: []*entities.TreeNode{
				{Item: entities.Condition{Type: "custom_attribute", Match: "exact", Name: "country", Value: "ca"}},
			}},
		},
	})
	s.mockProjectConfig.On("GetRegion").Return("AP").Maybe()
	logger := new(MockLogger)
	logger.On("Debug", mock.Anything).Maybe()
	service := &ExperimentCmabService{
		audienceTreeEvaluator: evaluator.NewMixedTreeEvaluator(s.logger),
		bucketer:              s.mockExperimentBucketer,
		cmabService:           s.mockCmabService,
		logger:                logger,
	}

	decision, decisionReasons, err := service.GetDecision(
		ExperimentDecisionContext{Experiment: &experiment, ProjectConfig: s.mockProjectConfig}, s.testUserContext, s.options)

	s.NoError(err)
	s.Nil(decision.Variation)
	s.Equal(reasons.FailedAudienceTargeting, decision.Reason)
	s.assertNoRegionNotSupportedReason(decisionReasons)
	logger.AssertNotCalled(s.T(), "Error", mock.Anything, mock.Anything)
	s.mockProjectConfig.AssertNotCalled(s.T(), "GetRegion")
	s.mockCmabService.AssertNotCalled(s.T(), "GetDecision", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *ExperimentCmabTestSuite) TestGetDecisionSkipsUnsupportedRegionWithCustomPredictionEndpoint() {
	s.cmabExperiment.Cmab.UseRegion = true
	s.mockProjectConfig.On("GetRegion").Return("AP")
	decisionContext := ExperimentDecisionContext{Experiment: &s.cmabExperiment, ProjectConfig: s.mockProjectConfig}
	service := NewExperimentCmabService("test_sdk_key", &cmab.Config{PredictionEndpointTemplate: "https://proxy.example.com/%s"})
	service.bucketer = s.mockExperimentBucketer
	service.cmabService = s.mockCmabService

	decision, _, err := service.GetDecision(decisionContext, s.testUserContext, s.options)

	s.NoError(err)
	s.Nil(decision.Variation)
	s.mockExperimentBucketer.AssertNotCalled(s.T(), "BucketToEntityID", mock.Anything, mock.Anything, mock.Anything)
	s.mockCmabService.AssertNotCalled(s.T(), "GetDecision", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func (s *ExperimentCmabTestSuite) TestGetDecisionUsesBucketingIDAttribute() {
	testCases := []struct {
		name                string
		bucketingID         interface{}
		expectedBucketingID string
		expectedReason      string
	}{
		{name: "custom bucketing ID", bucketingID: "custom_bucket", expectedBucketingID: "custom_bucket"},
		{
			name:                "invalid bucketing ID falls back to user ID",
			bucketingID:         42,
			expectedBucketingID: "test_user_1",
			expectedReason:      `Error computing bucketing ID for CMAB experiment cmab_experiment: invalid bucketing ID provided: "42"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, func() {
			userContext := entities.UserContext{
				ID:         "test_user_1",
				Attributes: map[string]interface{}{"$opt_bucketing_id": tc.bucketingID},
			}
			experimentBucketer := new(MockExperimentBucketer)
			experimentBucketer.On("BucketToEntityID", tc.expectedBucketingID, mock.Anything, entities.Group{}).
				Return(CmabDummyEntityID, reasons.BucketedIntoVariation, nil)
			cmabService := new(MockCmabService)
			cmabService.On("GetDecision", s.mockProjectConfig, userContext, "cmab_exp_1", s.options).
				Return(cmab.Decision{VariationID: "var1"}, nil)
			service := &ExperimentCmabService{bucketer: experimentBucketer, cmabService: cmabService, logger: s.logger}

			decision, decisionReasons, err := service.GetDecision(
				ExperimentDecisionContext{Experiment: &s.cmabExperiment, ProjectConfig: s.mockProjectConfig}, userContext, s.options)

			s.NoError(err)
			s.Require().NotNil(decision.Variation)
			s.Equal("var1", decision.Variation.ID)
			if tc.expectedReason != "" {
				s.Contains(decisionReasons.ToReport(), tc.expectedReason)
			}
			experimentBucketer.AssertExpectations(s.T())
		})
	}
}

func TestExperimentCmabTestSuite(t *testing.T) {
	suite.Run(t, new(ExperimentCmabTestSuite))
}

type recordingCmabClient struct {
	regions []string
}

func (c *recordingCmabClient) FetchDecision(_, _ string, _ map[string]interface{}, _, region string) (string, error) {
	c.regions = append(c.regions, region)
	return "cmab_var", nil
}

func TestCmabRegionRuleFallThrough(t *testing.T) {
	const (
		cmabField       = `"cmab": {"attributeIds": [], "trafficAllocation": 10000}`
		regionCmabField = `"regionCmab": {"attributeIds": [], "trafficAllocation": 10000}`
	)
	testCases := []struct {
		name              string
		regionField       string
		cmabFields        string
		expectedRegions   []string
		expectedRuleKey   string
		expectedVariation string
		skipReason        string
	}{
		{
			name:              "regionCmab in unsupported region falls through to next rule",
			regionField:       `"region": "AP",`,
			cmabFields:        regionCmabField,
			expectedRuleKey:   "ab_exp",
			expectedVariation: "ab_variation",
			skipReason:        "Region AP is not supported for cmab experiment cmab_exp.",
		},
		{
			name:              "regionCmab in lowercase unsupported region falls through to next rule",
			regionField:       `"region": "jp",`,
			cmabFields:        regionCmabField,
			expectedRuleKey:   "ab_exp",
			expectedVariation: "ab_variation",
			skipReason:        "Region jp is not supported for cmab experiment cmab_exp.",
		},
		{
			name:              "regionCmab wins over cmab in unsupported region",
			regionField:       `"region": "AP",`,
			cmabFields:        cmabField + ", " + regionCmabField,
			expectedRuleKey:   "ab_exp",
			expectedVariation: "ab_variation",
			skipReason:        "Region AP is not supported for cmab experiment cmab_exp.",
		},
		{
			name:              "regionCmab in EU",
			regionField:       `"region": "EU",`,
			cmabFields:        regionCmabField,
			expectedRegions:   []string{"EU"},
			expectedRuleKey:   "cmab_exp",
			expectedVariation: "cmab_variation",
		},
		{
			name:              "regionCmab without datafile region uses US",
			cmabFields:        regionCmabField,
			expectedRegions:   []string{"US"},
			expectedRuleKey:   "cmab_exp",
			expectedVariation: "cmab_variation",
		},
		{
			name:              "cmab in EU does not pass region",
			regionField:       `"region": "EU",`,
			cmabFields:        cmabField,
			expectedRegions:   []string{""},
			expectedRuleKey:   "cmab_exp",
			expectedVariation: "cmab_variation",
		},
		{
			name:              "cmab in unsupported region is still served",
			regionField:       `"region": "AP",`,
			cmabFields:        cmabField,
			expectedRegions:   []string{""},
			expectedRuleKey:   "cmab_exp",
			expectedVariation: "cmab_variation",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			datafile := fmt.Sprintf(`{
				"version": "4", "projectId": "1", "accountId": "1", "revision": "1", %s
				"experiments": [
					{"id": "cmab_exp_id", "key": "cmab_exp", "layerId": "l1", "status": "Running", "audienceIds": [],
					 "trafficAllocation": [], "variations": [{"id": "cmab_var", "key": "cmab_variation"}], %s},
					{"id": "ab_exp_id", "key": "ab_exp", "layerId": "l2", "status": "Running", "audienceIds": [],
					 "trafficAllocation": [{"entityId": "ab_var", "endOfRange": 10000}],
					 "variations": [{"id": "ab_var", "key": "ab_variation"}]}
				],
				"featureFlags": [{"id": "f1", "key": "flag_1", "rolloutId": "", "experimentIds": ["cmab_exp_id", "ab_exp_id"], "variables": []}]
			}`, tc.regionField, tc.cmabFields)
			projectConfig, err := datafileprojectconfig.NewDatafileProjectConfig([]byte(datafile), logging.GetLogger("", "DatafileProjectConfig"))
			require.NoError(t, err)
			feature, err := projectConfig.GetFeatureByKey("flag_1")
			require.NoError(t, err)

			cmabClient := &recordingCmabClient{}
			experimentCmabService := NewExperimentCmabService("", nil)
			experimentCmabService.cmabService = cmab.NewDefaultCmabService(cmab.ServiceOptions{
				CmabClient: cmabClient,
				CmabCache:  cache.NewLRUCache(10, time.Minute),
			})
			logger := logging.GetLogger("", "CompositeExperimentService")
			experimentService := &CompositeExperimentService{
				experimentServices: []ExperimentService{experimentCmabService, NewExperimentBucketerService(logger)},
				logger:             logger,
			}
			featureService := NewCompositeFeatureService("", experimentService)

			decision, decisionReasons, err := featureService.GetDecision(
				FeatureDecisionContext{Feature: &feature, ProjectConfig: projectConfig},
				entities.UserContext{ID: "user_1"},
				&decide.Options{IncludeReasons: true},
			)

			require.NoError(t, err)
			require.NotNil(t, decision.Variation)
			assert.Equal(t, FeatureTest, decision.Source)
			assert.Equal(t, tc.expectedRuleKey, decision.Experiment.Key)
			assert.Equal(t, tc.expectedVariation, decision.Variation.Key)
			assert.Equal(t, tc.expectedRegions, cmabClient.regions)
			if tc.skipReason != "" {
				assert.Contains(t, decisionReasons.ToReport(), tc.skipReason)
				assert.Nil(t, decision.CmabUUID)
			} else {
				assert.NotNil(t, decision.CmabUUID)
			}
		})
	}
}
