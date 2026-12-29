package dto

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUserWalletBalances(t *testing.T) {
	for _, tc := range []struct {
		name                                  string
		total, frozen, bonus, cash, available float64
	}{
		{"no bonus", 5, 0, 0, 5, 0},
		{"mixed", 1100, 0, 100, 1000, 100},
		{"bonus partly frozen", 2, 8, 5, 0, 2},
		{"all frozen", 0, 10, 10, 0, 0},
		{"overdrawn", -3, 1, 1, -3, 0},
		{"decimal precision", 0.3, 0, 0.29999999, 0.00000001, 0.29999999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := &service.User{Balance: tc.total, FrozenBalance: tc.frozen, BonusBalance: tc.bonus, PasswordHash: "private"}
			for _, dto := range []any{UserFromService(user), UserFromServiceAdmin(user)} {
				data, err := json.Marshal(dto)
				require.NoError(t, err)
				var got map[string]any
				require.NoError(t, json.Unmarshal(data, &got))
				require.Equal(t, tc.total, got["balance"])
				require.Equal(t, tc.cash, got["cash_balance"])
				require.Equal(t, tc.available, got["bonus_balance"])
				require.Equal(t, tc.frozen, got["frozen_balance"])
				require.NotContains(t, string(data), "private")
			}
		})
	}
}

func TestUserFromServiceAdmin_MapsActivityTimestamps(t *testing.T) {
	t.Parallel()

	lastLoginAt := time.Date(2026, time.April, 20, 10, 0, 0, 0, time.UTC)
	lastActiveAt := lastLoginAt.Add(15 * time.Minute)
	lastUsedAt := lastLoginAt.Add(45 * time.Minute)

	out := UserFromServiceAdmin(&service.User{
		ID:           42,
		Email:        "admin@example.com",
		Username:     "admin",
		Role:         service.RoleAdmin,
		Status:       service.StatusActive,
		LastActiveAt: &lastActiveAt,
		LastUsedAt:   &lastUsedAt,
	})

	require.NotNil(t, out)
	require.NotNil(t, out.LastActiveAt)
	require.NotNil(t, out.LastUsedAt)
	require.WithinDuration(t, lastActiveAt, *out.LastActiveAt, time.Second)
	require.WithinDuration(t, lastUsedAt, *out.LastUsedAt, time.Second)
}
