package service

import (
	"encoding/json"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const SettingKeyHolidayThemeSchedule = "holiday_theme_schedule"

// A single timed override, separate from the manual theme. A nil schedule
// disables the override, without changing the base theme.
type HolidayThemeSchedule struct {
	Theme    string    `json:"theme"`
	StartsAt time.Time `json:"starts_at"`
	EndsAt   time.Time `json:"ends_at"`
}

func (s *HolidayThemeSchedule) valid() bool {
	return (s.Theme == HolidayThemeChristmas || s.Theme == HolidayThemeNewYear) &&
		!s.StartsAt.IsZero() && !s.EndsAt.IsZero() && s.StartsAt.Before(s.EndsAt)
}

func (s *HolidayThemeSchedule) Equal(other *HolidayThemeSchedule) bool {
	if s == nil || other == nil {
		return s == other
	}
	return s.Theme == other.Theme && s.StartsAt.Equal(other.StartsAt) && s.EndsAt.Equal(other.EndsAt)
}

func (s *HolidayThemeSchedule) encode() (string, error) {
	if s == nil {
		return "", nil
	}
	if !s.valid() {
		return "", infraerrors.BadRequest("INVALID_HOLIDAY_THEME_SCHEDULE", "Select a holiday theme and provide a valid start and a later end time")
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return "", infraerrors.BadRequest("INVALID_HOLIDAY_THEME_SCHEDULE", "Invalid holiday theme schedule")
	}
	return string(raw), nil
}

func parseHolidayThemeSchedule(raw string) *HolidayThemeSchedule {
	var s HolidayThemeSchedule
	if raw == "" || json.Unmarshal([]byte(raw), &s) != nil || !s.valid() {
		return nil
	}
	return &s
}

// Existing clients see the current theme in holiday_theme. New clients also
// get the base and the window to honor both transitions without a page reload.
type PublicHolidayThemeSchedule struct {
	HolidayThemeSchedule
	BaseTheme string `json:"base_theme"`
}

func publicHolidayTheme(settings map[string]string, now time.Time) (string, *PublicHolidayThemeSchedule) {
	base := NormalizeHolidayTheme(settings[SettingKeyHolidayTheme])
	s := parseHolidayThemeSchedule(settings[SettingKeyHolidayThemeSchedule])
	if s == nil || !now.Before(s.EndsAt) {
		return base, nil
	}
	plan := &PublicHolidayThemeSchedule{HolidayThemeSchedule: *s, BaseTheme: base}
	if now.Before(s.StartsAt) {
		return base, plan
	}
	return s.Theme, plan
}

// CacheValidUntil prevents the embedded index from serving a pre-transition
// theme or ETag past its boundary even without another settings write.
func (p *PublicSettingsInjectionPayload) CacheValidUntil() time.Time {
	s := p.HolidayThemeSchedule
	if s == nil {
		return time.Time{}
	}
	if p.HolidayTheme == s.Theme {
		return s.EndsAt
	}
	return s.StartsAt
}
