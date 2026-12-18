package config

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

var errRetentionDuration = errors.New("invalid retention duration")

// ParseRetentionDuration parses one positive session retention duration,
// accepting Go durations plus day (d) and week (w) suffixes.
func ParseRetentionDuration(raw string) (time.Duration, error) {
	return parseRetentionDuration(raw)
}

// parseRetentionDuration accepts Go durations plus whole/float day (d) and
// week (w) suffixes so operator configs can say 14d or 2w.
func parseRetentionDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, errRetentionDuration
	}
	if duration, err := time.ParseDuration(raw); err == nil {
		if duration <= 0 {
			return 0, errRetentionDuration
		}
		return duration, nil
	}
	unit := raw[len(raw)-1]
	var multiplier time.Duration
	switch unit {
	case 'd':
		multiplier = 24 * time.Hour
	case 'w':
		multiplier = 7 * 24 * time.Hour
	default:
		return 0, errRetentionDuration
	}
	number, err := strconv.ParseFloat(strings.TrimSpace(raw[:len(raw)-1]), 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) || number <= 0 {
		return 0, errRetentionDuration
	}
	hours := number * multiplier.Hours()
	if hours > float64(math.MaxInt64)/float64(time.Hour) || hours <= 0 {
		return 0, errRetentionDuration
	}
	duration := time.Duration(hours * float64(time.Hour))
	if duration <= 0 {
		return 0, errRetentionDuration
	}
	return duration, nil
}

func durationError(path string) error {
	return configErr("config_value_invalid", path)
}

// applySessionRetention parses and validates the optional session_retention
// section onto an effective config. Zero or negative durations fail closed.
func applySessionRetention(cfg *Config, raw sessionRetentionYAML) error {
	if raw.Inactivity != nil {
		duration, err := parseRetentionDuration(*raw.Inactivity)
		if err != nil || duration <= 0 {
			return durationError("session_retention.inactivity")
		}
		cfg.SessionInactivity = duration
	}
	if raw.Prune != nil {
		duration, err := parseRetentionDuration(*raw.Prune)
		if err != nil || duration <= 0 {
			return durationError("session_retention.prune")
		}
		cfg.SessionPruneAfter = duration
	}
	return nil
}
