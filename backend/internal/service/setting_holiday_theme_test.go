//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

func TestNormalizeHolidayTheme(t *testing.T) {
	require.Equal(t, HolidayThemeDefault, NormalizeHolidayTheme(""))
	require.Equal(t, HolidayThemeDefault, NormalizeHolidayTheme("default"))
	require.Equal(t, HolidayThemeDefault, NormalizeHolidayTheme("unknown"))
	require.Equal(t, HolidayThemeChristmas, NormalizeHolidayTheme("christmas"))
	require.Equal(t, HolidayThemeChristmas, NormalizeHolidayTheme("  CHRISTMAS  "))
	require.Equal(t, HolidayThemeNewYear, NormalizeHolidayTheme("new_year"))
	require.Equal(t, HolidayThemeNewYear, NormalizeHolidayTheme("new-year"))
	require.Equal(t, HolidayThemeNewYear, NormalizeHolidayTheme("newyear"))
}

func TestHolidayThemeScheduleBoundariesAndCache(t *testing.T) {
	start := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	end := start.Add(72 * time.Hour)
	values := map[string]string{
		SettingKeyHolidayTheme:         HolidayThemeChristmas,
		SettingKeyHolidayThemeSchedule: `{"theme":"new_year","starts_at":"2027-01-01T00:00:00+08:00","ends_at":"2027-01-04T00:00:00+08:00"}`,
	}
	for _, tc := range []struct {
		at    time.Time
		theme string
		until time.Time
	}{
		{start.Add(-time.Nanosecond), HolidayThemeChristmas, start},
		{start, HolidayThemeNewYear, end},
		{end.Add(-time.Nanosecond), HolidayThemeNewYear, end},
		{end, HolidayThemeChristmas, time.Time{}},
	} {
		theme, plan := publicHolidayTheme(values, tc.at)
		require.Equal(t, tc.theme, theme)
		injected := &PublicSettingsInjectionPayload{HolidayTheme: theme, HolidayThemeSchedule: plan}
		require.True(t, tc.until.Equal(injected.CacheValidUntil()))
		if plan != nil {
			require.Equal(t, HolidayThemeChristmas, plan.BaseTheme)
		}
	}
	values[SettingKeyHolidayThemeSchedule] = "invalid"
	theme, plan := publicHolidayTheme(values, start)
	require.Nil(t, plan)
	require.Equal(t, HolidayThemeChristmas, theme)
}

func TestHolidayThemeSchedulePublicAndInjected(t *testing.T) {
	svc := NewSettingService(&settingPublicRepoStub{values: map[string]string{
		SettingKeyHolidayTheme:         HolidayThemeDefault,
		SettingKeyHolidayThemeSchedule: `{"theme":"new_year","starts_at":"2020-01-01T00:00:00+08:00","ends_at":"2099-01-04T00:00:00+08:00"}`,
	}}, &config.Config{})
	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, HolidayThemeNewYear, settings.HolidayTheme)
	require.NotNil(t, settings.HolidayThemeSchedule)
	require.Equal(t, HolidayThemeDefault, settings.HolidayThemeSchedule.BaseTheme)
	payload, err := svc.GetPublicSettingsForInjection(context.Background())
	require.NoError(t, err)
	injected := payload.(*PublicSettingsInjectionPayload)
	require.Equal(t, settings.HolidayTheme, injected.HolidayTheme)
	require.Equal(t, settings.HolidayThemeSchedule, injected.HolidayThemeSchedule)
}

func TestSettingService_GetPublicSettings_ExposesHolidayTheme(t *testing.T) {
	repo := &settingPublicRepoStub{
		values: map[string]string{
			SettingKeyHolidayTheme: "christmas",
		},
	}
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, HolidayThemeChristmas, settings.HolidayTheme)

	injectedAny, err := svc.GetPublicSettingsForInjection(context.Background())
	require.NoError(t, err)
	injected, ok := injectedAny.(*PublicSettingsInjectionPayload)
	require.True(t, ok)
	require.Equal(t, HolidayThemeChristmas, injected.HolidayTheme)

	missingSettings, err := NewSettingService(&settingPublicRepoStub{values: map[string]string{}}, &config.Config{}).
		GetPublicSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, HolidayThemeDefault, missingSettings.HolidayTheme)
}

func TestSettingService_UpdateSettings_PersistsNormalizedHolidayTheme(t *testing.T) {
	repo := &settingUpdateRepoStub{}
	svc := NewSettingService(repo, &config.Config{})

	err := svc.UpdateSettings(context.Background(), &SystemSettings{HolidayTheme: "new-year"})
	require.NoError(t, err)
	require.Equal(t, HolidayThemeNewYear, repo.updates[SettingKeyHolidayTheme])

	err = svc.UpdateSettings(context.Background(), &SystemSettings{HolidayTheme: "invalid"})
	require.NoError(t, err)
	require.Equal(t, HolidayThemeDefault, repo.updates[SettingKeyHolidayTheme])
}
