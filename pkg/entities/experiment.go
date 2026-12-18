/****************************************************************************
 * Copyright 2019,2021-2026 Optimizely, Inc. and contributors                   *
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

// Package entities //
package entities

// Variation represents a variation in the experiment
type Variation struct {
	ID             string
	Variables      map[string]VariationVariable
	Key            string
	FeatureEnabled bool
}

// Cmab represents the Contextual Multi-Armed Bandit configuration for an experiment
type Cmab struct {
	AttributeIds      []string `json:"attributes"`
	TrafficAllocation int      `json:"trafficAllocation"`
	UseRegion         bool     `json:"useRegion"`
}

// Experiment represents an experiment
type Experiment struct {
	AudienceIds           []string
	AudienceConditions    interface{}
	ID                    string
	LayerID               string
	Key                   string
	Variations            map[string]Variation // keyed by variation ID
	VariationKeyToIDMap   map[string]string
	TrafficAllocation     []Range
	GroupID               string
	AudienceConditionTree *TreeNode
	Whitelist             map[string]string
	IsFeatureExperiment   bool
	Type                  ExperimentType
	Cmab                  *Cmab
}

// Range represents bucketing range that the specify entityID falls into
type Range struct {
	EntityID   string
	EndOfRange int
}

// VariationVariable represents a Variable object from the Variation
type VariationVariable struct {
	ID    string
	Value string
}

// ExperimentType represents the type of an experiment
type ExperimentType string

const (
	ExperimentTypeAB   ExperimentType = "ab"
	ExperimentTypeMAB  ExperimentType = "mab"
	ExperimentTypeCMAB ExperimentType = "cmab"
	ExperimentTypeTD   ExperimentType = "td"
	ExperimentTypeFR   ExperimentType = "fr"
)

// HoldoutStatus represents the status of a holdout
type HoldoutStatus string

const (
	// HoldoutStatusRunning - the holdout status is running
	HoldoutStatusRunning HoldoutStatus = "Running"
)

// Holdout represents a holdout that can be applied to feature flags
type Holdout struct {
	ID                    string
	Key                   string
	Status                HoldoutStatus
	AudienceIds           []string
	AudienceConditions    interface{}
	Variations            map[string]Variation // keyed by variation ID
	TrafficAllocation     []Range
	AudienceConditionTree *TreeNode
	// IncludedRules carries per-rule targeting for local holdouts. The datafile
	// section determines scope; `DatafileProjectConfig` strips `IncludedRules` on
	// entries from the `holdouts` section, so nil here is equivalent to global.
	IncludedRules             *[]string
	ExcludeTargetedDeliveries bool
}

// IsGlobal returns true if this holdout is global (applies to all rules across all flags).
// Scope is set by the datafile section (`holdouts` vs `localHoldouts`); since
// `IncludedRules` is stripped on `holdouts` entries at parse time, nil here matches
// section membership.
func (h *Holdout) IsGlobal() bool {
	return h.IncludedRules == nil
}
