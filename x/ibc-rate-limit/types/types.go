package types

import (
	"fmt"
	"strings"

	channeltypes "github.com/lfdt-ibc/ibc-go/v11/modules/core/04-channel/types"
	ibcexported "github.com/lfdt-ibc/ibc-go/v11/modules/core/exported"
)

// DefaultGenesis returns the default genesis state
func DefaultGenesis() *GenesisState {
	return &GenesisState{
		Params: DefaultParams(),
	}
}

// Validate performs basic genesis state validation returning an error upon any failure.
func (gs GenesisState) Validate() error {
	return gs.Params.Validate()
}

// DefaultParams returns default parameters
func DefaultParams() Params {
	return Params{
		RateLimits: []RateLimitConfig{}, // Empty by default (no rate limits)
	}
}

// Validate validates params
func (p Params) Validate() error {
	type channelDenomKey struct {
		channelID string
		denom     string
	}
	seen := make(map[channelDenomKey]int, len(p.RateLimits))
	for i, config := range p.RateLimits {
		if err := config.Validate(); err != nil {
			return fmt.Errorf("invalid rate limit config at index %d: %w", i, err)
		}
		k := channelDenomKey{channelID: config.ChannelId, denom: config.Denom}
		if prevIdx, exists := seen[k]; exists {
			return fmt.Errorf("duplicate rate limit config for channel_id=%q denom=%q at indices %d and %d", config.ChannelId, config.Denom, prevIdx, i)
		}
		seen[k] = i
	}
	return nil
}

// Validate validates a rate limit config
func (c RateLimitConfig) Validate() error {
	// Denom must always be specified (no empty denoms allowed)
	if c.Denom == "" {
		return fmt.Errorf("denom must be specified (empty denoms are not allowed)")
	}
	if strings.ContainsRune(c.ChannelId, '|') {
		return fmt.Errorf("channel_id must not contain delimiter '|': %q", c.ChannelId)
	}
	if strings.ContainsRune(c.Denom, '|') {
		return fmt.Errorf("denom must not contain delimiter '|': %q", c.Denom)
	}

	type timeframeKey struct {
		timeframeType     TimeframeType
		timeframeDuration int64
	}

	// Validate supply shift limits and reject duplicate (TimeframeType, TimeframeDuration) pairs
	seenSupply := make(map[timeframeKey]int, len(c.SupplyShiftLimits))
	for i, limit := range c.SupplyShiftLimits {
		if err := limit.Validate(); err != nil {
			return fmt.Errorf("invalid supply_shift_limits[%d]: %w", i, err)
		}
		tk := timeframeKey{timeframeType: limit.TimeframeType, timeframeDuration: limit.TimeframeDuration}
		if prevIdx, exists := seenSupply[tk]; exists {
			return fmt.Errorf("duplicate supply_shift_limits timeframe (%s, %d) at indices %d and %d", limit.TimeframeType, limit.TimeframeDuration, prevIdx, i)
		}
		seenSupply[tk] = i
	}

	// Validate unique sender limits and reject duplicate (TimeframeType, TimeframeDuration) pairs
	seenSenders := make(map[timeframeKey]int, len(c.UniqueSenderLimits))
	for i, limit := range c.UniqueSenderLimits {
		if err := limit.Validate(); err != nil {
			return fmt.Errorf("invalid unique_sender_limits[%d]: %w", i, err)
		}
		tk := timeframeKey{timeframeType: limit.TimeframeType, timeframeDuration: limit.TimeframeDuration}
		if prevIdx, exists := seenSenders[tk]; exists {
			return fmt.Errorf("duplicate unique_sender_limits timeframe (%s, %d) at indices %d and %d", limit.TimeframeType, limit.TimeframeDuration, prevIdx, i)
		}
		seenSenders[tk] = i
	}

	// Validate address limits and reject duplicate (TimeframeType, TimeframeDuration) pairs
	seenAddress := make(map[timeframeKey]int, len(c.AddressLimits))
	for i, limit := range c.AddressLimits {
		if err := limit.Validate(); err != nil {
			return fmt.Errorf("invalid address_limits[%d]: %w", i, err)
		}
		tk := timeframeKey{timeframeType: limit.TimeframeType, timeframeDuration: limit.TimeframeDuration}
		if prevIdx, exists := seenAddress[tk]; exists {
			return fmt.Errorf("duplicate address_limits timeframe (%s, %d) at indices %d and %d", limit.TimeframeType, limit.TimeframeDuration, prevIdx, i)
		}
		seenAddress[tk] = i
	}

	return nil
}

// Validate validates a timeframe limit
func (t TimeframeLimit) Validate() error {
	if t.MaxAmount.IsNil() {
		return fmt.Errorf("max_amount cannot be nil")
	}
	if t.MaxAmount.IsNegative() {
		return fmt.Errorf("max_amount cannot be negative: %s", t.MaxAmount)
	}
	return validateTimeframeDuration(t.TimeframeType, t.TimeframeDuration)
}

// Validate validates a unique sender limit
func (u UniqueSenderLimit) Validate() error {
	if u.MaxUniqueSenders < 0 {
		return fmt.Errorf("max_unique_senders cannot be negative: %d", u.MaxUniqueSenders)
	}
	return validateTimeframeDuration(u.TimeframeType, u.TimeframeDuration)
}

// Validate validates an address limit
func (a AddressLimit) Validate() error {
	if a.MaxTransfers < 0 {
		return fmt.Errorf("max_transfers cannot be negative: %d", a.MaxTransfers)
	}
	if a.MaxAmount.IsNil() {
		return fmt.Errorf("max_amount cannot be nil")
	}
	if a.MaxAmount.IsNegative() {
		return fmt.Errorf("max_amount cannot be negative: %s", a.MaxAmount)
	}
	return validateTimeframeDuration(a.TimeframeType, a.TimeframeDuration)
}

const (
	SecondsPerHour int64 = 3600
	SecondsPerDay  int64 = 24 * 3600

	// Safe upper bounds on timeframe durations to prevent int64 overflow and
	// effectively-infinite rate-limit windows.
	MaxBlockTimeframeDuration int64 = 1_000_000_000 // 10^9 blocks
	MaxHourTimeframeDuration  int64 = 365 * 24      // 365 days in hours
	MaxDayTimeframeDuration   int64 = 365           // 365 days
)

// TimeframeDurationInSeconds converts an HOUR or DAY timeframe duration to
// seconds. BLOCK durations are returned unchanged (they are counted in blocks).
func TimeframeDurationInSeconds(timeframeType TimeframeType, timeframeDuration int64) int64 {
	switch timeframeType {
	case TimeframeType_TIMEFRAME_TYPE_HOUR:
		return timeframeDuration * SecondsPerHour
	case TimeframeType_TIMEFRAME_TYPE_DAY:
		return timeframeDuration * SecondsPerDay
	default:
		return timeframeDuration
	}
}

// validateTimeframeDuration allowlists only BLOCK, HOUR, and DAY timeframe types
// and enforces positive, safely-bounded durations.
func validateTimeframeDuration(timeframeType TimeframeType, timeframeDuration int64) error {
	if timeframeDuration <= 0 {
		return fmt.Errorf("timeframe_duration must be positive: %d", timeframeDuration)
	}
	switch timeframeType {
	case TimeframeType_TIMEFRAME_TYPE_BLOCK:
		if timeframeDuration > MaxBlockTimeframeDuration {
			return fmt.Errorf("timeframe_duration too large for BLOCK (max %d): %d", MaxBlockTimeframeDuration, timeframeDuration)
		}
		return nil
	case TimeframeType_TIMEFRAME_TYPE_HOUR:
		if timeframeDuration > MaxHourTimeframeDuration {
			return fmt.Errorf("timeframe_duration too large for HOUR (max %d): %d", MaxHourTimeframeDuration, timeframeDuration)
		}
		return nil
	case TimeframeType_TIMEFRAME_TYPE_DAY:
		if timeframeDuration > MaxDayTimeframeDuration {
			return fmt.Errorf("timeframe_duration too large for DAY (max %d): %d", MaxDayTimeframeDuration, timeframeDuration)
		}
		return nil
	case TimeframeType_TIMEFRAME_TYPE_UNSPECIFIED:
		return fmt.Errorf("timeframe_type must be specified")
	default:
		return fmt.Errorf("unsupported timeframe_type: %d", timeframeType)
	}
}

// FindMatchingConfig finds the first rate limit config that matches the given channel and denom
// Returns nil if no config matches
// Matching rules:
// - Empty channel_id matches all channels
// - Denom must exactly match (empty denoms are not allowed in configs)
// - Both must match (channel can be empty to match all, but denom must match exactly)
func (p Params) FindMatchingConfig(channelID, denom string) *RateLimitConfig {
	matches := p.FindMatchingConfigs(channelID, denom)
	if len(matches) == 0 {
		return nil
	}
	return matches[0]
}

// FindMatchingConfigs returns all rate limit configs that match the given channel and denom
// (both exact-channel configs and wildcard "" configs) so stricter per-channel limits are
// never shadowed by wildcards and global wildcard caps always hold.
func (p Params) FindMatchingConfigs(channelID, denom string) []*RateLimitConfig {
	var matches []*RateLimitConfig
	for i := range p.RateLimits {
		config := &p.RateLimits[i]

		// Check channel match (empty channel_id matches all channels)
		channelMatch := config.ChannelId == "" || config.ChannelId == channelID

		// Check denom match (must match exactly, empty denoms are not allowed)
		denomMatch := config.Denom == denom

		if channelMatch && denomMatch {
			matches = append(matches, config)
		}
	}
	return matches
}

// FlowChannelID returns the channel id under which flow for a packet on
// channelID is tracked. A wildcard config (empty ChannelId) matches every
// channel and aggregates all of them under the empty id, so opening more
// channels does not grant more quota.
func (c RateLimitConfig) FlowChannelID(channelID string) string {
	if c.ChannelId == "" {
		return ""
	}
	return channelID
}

// NewCustomErrorAcknowledgement creates a custom error acknowledgement with a deterministic error string
// IMPORTANT: The error string must be deterministic (no traces, logs, or non-deterministic values)
// This is used instead of channeltypes.NewErrorAcknowledgement to provide more friendly error messages
func NewCustomErrorAcknowledgement(errorMsg string) ibcexported.Acknowledgement {
	return channeltypes.Acknowledgement{
		Response: &channeltypes.Acknowledgement_Error{
			Error: fmt.Sprintf("ibc-rate-limit: %s", errorMsg),
		},
	}
}

// NewSuccessAcknowledgement creates a success acknowledgement
// This is used internally to indicate successful execution
func NewSuccessAcknowledgement() ibcexported.Acknowledgement {
	return channeltypes.NewResultAcknowledgement([]byte("success"))
}

// IsSuccessAcknowledgement checks if an acknowledgement indicates success
func IsSuccessAcknowledgement(ack ibcexported.Acknowledgement) bool {
	return ack.Success()
}
