package admin

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettingsHolidayThemeWritableAndPreservedWhenOmitted(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{
		service.SettingKeyHolidayTheme: service.HolidayThemeDefault,
	})

	rec := doUpdateSettings(t, h, map[string]any{
		"holiday_theme": service.HolidayThemeChristmas,
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.HolidayThemeChristmas, repo.values[service.SettingKeyHolidayTheme])

	var payload struct {
		Data struct {
			HolidayTheme string `json:"holiday_theme"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, service.HolidayThemeChristmas, payload.Data.HolidayTheme)

	// Omitting holiday_theme in a partial payload must preserve the existing theme.
	rec = doUpdateSettings(t, h, map[string]any{
		"site_name": "Festive Site",
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.HolidayThemeChristmas, repo.values[service.SettingKeyHolidayTheme])

	// Switching to new_year normalizes and persists cleanly.
	rec = doUpdateSettings(t, h, map[string]any{
		"holiday_theme": "new-year",
	}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, service.HolidayThemeNewYear, repo.values[service.SettingKeyHolidayTheme])
}

func TestDiffSettingsIncludesHolidayTheme(t *testing.T) {
	changed := diffSettings(
		&service.SystemSettings{HolidayTheme: service.HolidayThemeDefault},
		&service.SystemSettings{HolidayTheme: service.HolidayThemeChristmas},
		nil,
		nil,
		UpdateSettingsRequest{},
	)
	require.Contains(t, changed, service.SettingKeyHolidayTheme)
}

func TestUpdateSettingsHolidayThemeSchedule(t *testing.T) {
	h, repo := newStepUpSwitchTestHandler(t, map[string]string{"holiday_theme": "default"})
	plan := map[string]any{
		"theme": "new_year", "starts_at": "2027-01-01T00:00:00+08:00", "ends_at": "2027-01-04T00:00:00+08:00",
	}
	const key = "holiday_theme_schedule"
	rec := doUpdateSettings(t, h, map[string]any{key: plan}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	saved := repo.values[key]
	require.NotEmpty(t, saved)
	var payload struct {
		Data map[string]any `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
	require.Equal(t, plan, payload.Data[key])
	require.Equal(t, "default", payload.Data["holiday_theme"])

	rec = doUpdateSettings(t, h, map[string]any{"site_name": "Other setting"}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, saved, repo.values[key])
	for _, invalid := range []map[string]any{
		{"theme": "new_year"},
		{"theme": "invalid", "starts_at": plan["starts_at"], "ends_at": plan["ends_at"]},
		{"theme": "new_year", "starts_at": plan["ends_at"], "ends_at": plan["starts_at"]},
		{"theme": "new_year", "starts_at": plan["starts_at"], "ends_at": plan["starts_at"]},
		{"theme": "new_year", "starts_at": "2027-01-01T00:00:00", "ends_at": plan["ends_at"]},
	} {
		rec = doUpdateSettings(t, h, map[string]any{key: invalid}, nil)
		require.Equal(t, http.StatusBadRequest, rec.Code, invalid)
		require.Equal(t, saved, repo.values[key])
	}
	rec = doUpdateSettings(t, h, map[string]any{key: nil}, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Empty(t, repo.values[key])
}
