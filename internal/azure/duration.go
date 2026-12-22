package azure

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	minMinutes = 30
	maxMinutes = 24 * 60
)

// roundMinutes rounds minutes to the nearest 30. A value outside 30m to 24h is
// an error, because a silent change would grant a duration nobody asked for.
func roundMinutes(minutes float64) (int, error) {
	if !(minutes >= minMinutes && minutes <= maxMinutes) {
		return 0, fmt.Errorf("duration out of range; use 30m to 24h")
	}
	return int(minutes+15) / 30 * 30, nil
}

// FormatDuration converts minutes to ISO 8601 duration (PT1H30M).
func FormatDuration(minutes int) string {
	hours := minutes / 60
	mins := minutes % 60
	switch {
	case mins == 0:
		return fmt.Sprintf("PT%dH", hours)
	case hours == 0:
		return fmt.Sprintf("PT%dM", mins)
	default:
		return fmt.Sprintf("PT%dH%dM", hours, mins)
	}
}

// HumanDuration converts minutes to the short form (1h30m).
func HumanDuration(minutes int) string {
	return strings.ToLower(strings.TrimPrefix(FormatDuration(minutes), "PT"))
}

// ParseDurationMinutes parses a human duration string (1h, 30m, 1h30m, 1.5h)
// or its ISO 8601 form (PT1H, PT30M, PT1H30M) into minutes, rounded to the
// nearest 30. Input is case-insensitive. A value outside 30m to 24h is an error.
func ParseDurationMinutes(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	minutes, ok := exactMinutes(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "pt"))
	if !ok {
		return 0, fmt.Errorf("unrecognised duration %q; expected a duration like 30m, 1h, 1h30m, or 1.5h", s)
	}
	rounded, err := roundMinutes(minutes)
	if err != nil {
		return 0, fmt.Errorf("parse %q: %w", s, err)
	}
	return rounded, nil
}

func exactMinutes(s string) (float64, bool) {
	if hPart, rest, ok := strings.Cut(s, "h"); ok && strings.HasSuffix(rest, "m") {
		h, hErr := strconv.Atoi(hPart)
		m, mErr := strconv.Atoi(strings.TrimSuffix(rest, "m"))
		return float64(h)*60 + float64(m), hErr == nil && mErr == nil && h >= 0 && m >= 0
	}
	if num, ok := strings.CutSuffix(s, "h"); ok {
		h, err := strconv.ParseFloat(num, 64)
		return h * 60, err == nil
	}
	if num, ok := strings.CutSuffix(s, "m"); ok {
		m, err := strconv.Atoi(num)
		return float64(m), err == nil
	}
	return 0, false
}
