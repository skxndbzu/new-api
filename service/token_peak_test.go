package service

import (
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenPeakDayRangeUsesAsiaShanghai(t *testing.T) {
	now := time.Date(2026, 8, 4, 16, 5, 0, 0, time.UTC)
	start, end := tokenPeakDayRange(now)

	assert.Equal(t, "2026-08-05 00:00:00 +0800 Asia/Shanghai", start.String())
	assert.Equal(t, "2026-08-06 00:00:00 +0800 Asia/Shanghai", end.String())
}

func TestNextTokenPeakSettlementUses0010Boundary(t *testing.T) {
	before := time.Date(2026, 8, 4, 16, 5, 0, 0, time.UTC)
	after := time.Date(2026, 8, 4, 16, 11, 0, 0, time.UTC)

	assert.True(t, time.Date(2026, 8, 4, 16, 10, 0, 0, time.UTC).Equal(nextTokenPeakSettlement(before)))
	assert.True(t, time.Date(2026, 8, 5, 16, 10, 0, 0, time.UTC).Equal(nextTokenPeakSettlement(after)))
}

func TestRetryTokenPeakSettlementRetriesTwiceThenSucceeds(t *testing.T) {
	attempts := 0
	waits := make([]time.Duration, 0, tokenPeakSettlementRetries)

	err := retryTokenPeakSettlement(func() error {
		attempts++
		if attempts <= tokenPeakSettlementRetries {
			return errors.New("temporary database failure")
		}
		return nil
	}, func(delay time.Duration) {
		waits = append(waits, delay)
	})

	require.NoError(t, err)
	assert.Equal(t, tokenPeakSettlementRetries+1, attempts)
	assert.Equal(t, []time.Duration{time.Minute, time.Minute}, waits)
}

func TestRetryTokenPeakSettlementStopsAfterTwoRetries(t *testing.T) {
	attempts := 0
	waits := make([]time.Duration, 0, tokenPeakSettlementRetries)
	expectedErr := errors.New("database unavailable")

	err := retryTokenPeakSettlement(func() error {
		attempts++
		return expectedErr
	}, func(delay time.Duration) {
		waits = append(waits, delay)
	})

	require.ErrorIs(t, err, expectedErr)
	assert.Equal(t, tokenPeakSettlementRetries+1, attempts)
	assert.Equal(t, []time.Duration{time.Minute, time.Minute}, waits)
}

func TestTokenPeakTokensNeededHonorsUserIDTieBreak(t *testing.T) {
	target := model.TokenRankingTotal{UserID: 10, TotalTokens: 100}

	assert.Equal(t, int64(20), tokenPeakTokensNeeded(target, model.TokenRankingTotal{UserID: 5, TotalTokens: 80}))
	assert.Equal(t, int64(21), tokenPeakTokensNeeded(target, model.TokenRankingTotal{UserID: 15, TotalTokens: 80}))
}

func TestTokenPeakSpendEligibilityUsesQuotaPerUnit(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	assert.True(t, tokenPeakSpendEligible(500_000, 1))
	assert.False(t, tokenPeakSpendEligible(499_999, 1))
	assert.True(t, tokenPeakSpendEligible(0, 0))
	assert.False(t, tokenPeakSpendEligible(500_000, 2))
}

func TestTokenPeakSpendUSDUsesCurrentQuotaPerUnit(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 250_000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	assert.Equal(t, 2.0, tokenPeakSpendUSD(500_000))
	assert.Zero(t, tokenPeakSpendUSD(-1))
}

func TestTokenPeakSettlementRequiresSpendWithoutMovingRewardPositions(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500_000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	rankings := []model.TokenRankingTotal{
		{UserID: 1, RankingName: "first", TotalTokens: 100, TotalQuota: 100_000},
		{UserID: 2, RankingName: "second", TotalTokens: 90, TotalQuota: 500_000},
	}
	rewards := []operation_setting.TokenPeakReward{
		{Position: 1, RewardQuota: 1000},
		{Position: 2, RewardQuota: 500},
	}

	entries := tokenPeakSettlementEntries(rankings, rewards, 1)
	require.Equal(t, []model.TokenRankingSettlementEntry{{
		Position: 2, UserID: 2, RankingName: "second", TotalTokens: 90, RewardQuota: 500,
	}}, entries)
}

func TestLongestTokenPeakStreakRequiresConsecutiveDays(t *testing.T) {
	days := []model.TokenRankingDay{
		{RankingDate: "2026-08-01", ChampionUserID: 2, ChampionName: "bob"},
		{RankingDate: "2026-08-02", ChampionUserID: 2, ChampionName: "bob"},
		{RankingDate: "2026-08-04", ChampionUserID: 2, ChampionName: "bob"},
		{RankingDate: "2026-08-05", ChampionUserID: 1, ChampionName: "alice"},
		{RankingDate: "2026-08-06", ChampionUserID: 1, ChampionName: "alice"},
		{RankingDate: "2026-08-07", ChampionUserID: 1, ChampionName: "alice"},
	}

	record := longestTokenPeakStreak(days)
	require.Equal(t, "alice", record.RankingName)
	assert.Equal(t, 3, record.StreakDays)
}
