package service

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/shopspring/decimal"
)

const (
	tokenPeakTimezone             = "Asia/Shanghai"
	tokenPeakRankingCacheTTL      = 5 * time.Minute
	tokenPeakSettlementHour       = 0
	tokenPeakSettlementMinute     = 10
	tokenPeakSettlementRetries    = 2
	tokenPeakSettlementRetryDelay = time.Minute
	tokenPeakTopLimit             = 10
)

var tokenPeakLocation = time.FixedZone(tokenPeakTimezone, 8*60*60)

type tokenPeakRankingCacheValue struct {
	startTime int64
	endTime   int64
	expiresAt time.Time
	updatedAt int64
	rankings  []model.TokenRankingTotal
}

var (
	tokenPeakRankingCacheMu sync.RWMutex
	tokenPeakRankingCache   tokenPeakRankingCacheValue
	tokenPeakSettlementOnce sync.Once
)

func GetTokenPeakConfig(now time.Time) dto.TokenPeakConfig {
	setting := operation_setting.GetTokenPeakSetting()
	rewards := make([]dto.TokenPeakReward, 0, len(setting.Rewards))
	for _, reward := range setting.Rewards {
		rewards = append(rewards, dto.TokenPeakReward{
			Position:    reward.Position,
			RewardQuota: reward.RewardQuota,
		})
	}
	return dto.TokenPeakConfig{
		Enabled:              setting.Enabled,
		RewardCount:          setting.RewardCount,
		Rewards:              rewards,
		MinimumDailySpendUSD: setting.MinimumDailySpendUSD,
		NextSettlementAt:     nextTokenPeakSettlement(now).Unix(),
	}
}

func UpdateTokenPeakConfig(request dto.UpdateTokenPeakConfigRequest, now time.Time) (dto.TokenPeakConfig, error) {
	current := operation_setting.GetTokenPeakSetting()
	rewards := make([]operation_setting.TokenPeakReward, 0, len(request.Rewards))
	for _, reward := range request.Rewards {
		rewards = append(rewards, operation_setting.TokenPeakReward{
			Position:    reward.Position,
			RewardQuota: reward.RewardQuota,
		})
	}
	next := operation_setting.TokenPeakSetting{
		Enabled:              request.Enabled,
		RewardCount:          request.RewardCount,
		Rewards:              rewards,
		MinimumDailySpendUSD: request.MinimumDailySpendUSD,
		StartedAt:            current.StartedAt,
	}
	if request.Enabled && !current.Enabled {
		next.StartedAt = now.Unix()
	}
	if err := operation_setting.ValidateTokenPeakSetting(next); err != nil {
		return dto.TokenPeakConfig{}, err
	}
	rewardJSON, err := common.Marshal(next.Rewards)
	if err != nil {
		return dto.TokenPeakConfig{}, err
	}
	err = model.UpdateOptionsBulk(map[string]string{
		"token_peak_setting.enabled":                 strconv.FormatBool(next.Enabled),
		"token_peak_setting.reward_count":            strconv.Itoa(next.RewardCount),
		"token_peak_setting.rewards":                 string(rewardJSON),
		"token_peak_setting.minimum_daily_spend_usd": strconv.FormatFloat(next.MinimumDailySpendUSD, 'f', -1, 64),
		"token_peak_setting.started_at":              strconv.FormatInt(next.StartedAt, 10),
	})
	if err != nil {
		return dto.TokenPeakConfig{}, err
	}
	return GetTokenPeakConfig(now), nil
}

func GetTokenPeakToday(userID int, now time.Time) (dto.TokenPeakToday, error) {
	start, end := tokenPeakDayRange(now)
	rankings, updatedAt, err := getTokenPeakRankings(start.Unix(), end.Unix(), now)
	if err != nil {
		return dto.TokenPeakToday{}, err
	}
	setting := operation_setting.GetTokenPeakSetting()
	rewardByPosition := make(map[int]int, len(setting.Rewards))
	for _, reward := range setting.Rewards {
		rewardByPosition[reward.Position] = reward.RewardQuota
	}

	entries := make([]dto.TokenPeakRankingEntry, 0, len(rankings))
	for index, ranking := range rankings {
		position := index + 1
		entry := dto.TokenPeakRankingEntry{
			Position:    position,
			RankingName: ranking.RankingName,
			TotalTokens: ranking.TotalTokens,
		}
		if position > 1 {
			gap := tokenPeakTokensNeeded(rankings[index-1], ranking)
			entry.TokensToOvertake = &gap
		}
		entry.RewardEligible = tokenPeakSpendEligible(ranking.TotalQuota, setting.MinimumDailySpendUSD)
		if rewardQuota, ok := rewardByPosition[position]; ok && entry.RewardEligible {
			reward := rewardQuota
			entry.RewardQuota = &reward
		}
		entries = append(entries, entry)
	}

	performance, err := getTokenPeakUserPerformance(userID, start.Unix(), end.Unix(), rankings, rewardByPosition, setting.MinimumDailySpendUSD)
	if err != nil {
		return dto.TokenPeakToday{}, err
	}
	return dto.TokenPeakToday{
		Rankings:  entries,
		MyRanking: performance,
		UpdatedAt: updatedAt,
		Timezone:  tokenPeakTimezone,
	}, nil
}

func getTokenPeakUserPerformance(
	userID int,
	startTime int64,
	endTime int64,
	rankings []model.TokenRankingTotal,
	rewardByPosition map[int]int,
	minimumDailySpendUSD float64,
) (dto.TokenPeakUserPerformance, error) {
	performance := dto.TokenPeakUserPerformance{}
	userTotal, err := model.GetTokenRankingUserTotal(userID, startTime, endTime)
	if err != nil {
		return performance, err
	}
	performance.TotalTokens = userTotal.TotalTokens
	performance.DailySpendUSD = tokenPeakSpendUSD(userTotal.TotalQuota)
	performance.MinimumDailySpendUSD = minimumDailySpendUSD
	performance.RewardEligible = tokenPeakSpendEligible(userTotal.TotalQuota, minimumDailySpendUSD)

	if userTotal.TotalTokens > 0 {
		ahead, err := model.CountTokenRankingUsersAhead(userID, userTotal.TotalTokens, startTime, endTime)
		if err != nil {
			return performance, err
		}
		position64 := ahead + 1
		if position64 <= tokenPeakTopLimit {
			position := int(position64)
			performance.CurrentPosition = &position
			if rewardQuota, ok := rewardByPosition[position]; ok && performance.RewardEligible {
				reward := rewardQuota
				performance.EstimatedRewardQuota = &reward
				rewardPosition := position
				performance.RewardPosition = &rewardPosition
			}
			if position > 1 && position-2 < len(rankings) {
				target := rankings[position-2]
				gap := tokenPeakTokensNeeded(target, model.TokenRankingTotal{
					UserID:      userID,
					TotalTokens: userTotal.TotalTokens,
				})
				performance.TokensToOvertake = &gap
				targetPosition := position - 1
				performance.OvertakePosition = &targetPosition
			}
			return performance, nil
		}
	}

	if len(rankings) < tokenPeakTopLimit {
		gap := int64(1)
		performance.TokensToRank = &gap
		targetPosition := len(rankings) + 1
		performance.TargetPosition = &targetPosition
		return performance, nil
	}
	target := rankings[tokenPeakTopLimit-1]
	gap := tokenPeakTokensNeeded(target, model.TokenRankingTotal{
		UserID:      userID,
		TotalTokens: userTotal.TotalTokens,
	})
	performance.TokensToRank = &gap
	targetPosition := tokenPeakTopLimit
	performance.TargetPosition = &targetPosition
	return performance, nil
}

func tokenPeakSpendUSD(quota int64) float64 {
	if quota <= 0 || common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return 0
	}
	return decimal.NewFromInt(quota).Div(decimal.NewFromFloat(common.QuotaPerUnit)).InexactFloat64()
}

func tokenPeakSpendEligible(quota int64, minimumUSD float64) bool {
	if math.IsNaN(minimumUSD) || math.IsInf(minimumUSD, 0) {
		return false
	}
	if minimumUSD <= 0 {
		return true
	}
	if quota <= 0 || common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return false
	}
	return decimal.NewFromInt(quota).GreaterThanOrEqual(decimal.NewFromFloat(minimumUSD).Mul(decimal.NewFromFloat(common.QuotaPerUnit)))
}

func tokenPeakSettlementEntries(
	rankings []model.TokenRankingTotal,
	rewards []operation_setting.TokenPeakReward,
	minimumDailySpendUSD float64,
) []model.TokenRankingSettlementEntry {
	entries := make([]model.TokenRankingSettlementEntry, 0, min(len(rankings), len(rewards)))
	for index, ranking := range rankings {
		if index >= len(rewards) {
			break
		}
		if !tokenPeakSpendEligible(ranking.TotalQuota, minimumDailySpendUSD) {
			continue
		}
		entries = append(entries, model.TokenRankingSettlementEntry{
			Position:    index + 1,
			UserID:      ranking.UserID,
			RankingName: ranking.RankingName,
			TotalTokens: ranking.TotalTokens,
			RewardQuota: rewards[index].RewardQuota,
		})
	}
	return entries
}

func tokenPeakTokensNeeded(target, contender model.TokenRankingTotal) int64 {
	difference := target.TotalTokens - contender.TotalTokens
	if difference < 0 {
		return 0
	}
	if contender.UserID < target.UserID {
		return difference
	}
	if difference == math.MaxInt64 {
		return math.MaxInt64
	}
	return difference + 1
}

func getTokenPeakRankings(startTime, endTime int64, now time.Time) ([]model.TokenRankingTotal, int64, error) {
	tokenPeakRankingCacheMu.RLock()
	cached := tokenPeakRankingCache
	if cached.startTime == startTime && cached.endTime == endTime && now.Before(cached.expiresAt) {
		rankings := append([]model.TokenRankingTotal(nil), cached.rankings...)
		tokenPeakRankingCacheMu.RUnlock()
		return rankings, cached.updatedAt, nil
	}
	tokenPeakRankingCacheMu.RUnlock()

	rankings, err := model.GetTokenRankingTotals(startTime, endTime, tokenPeakTopLimit)
	if err != nil {
		return nil, 0, err
	}
	updatedAt := now.Unix()
	tokenPeakRankingCacheMu.Lock()
	tokenPeakRankingCache = tokenPeakRankingCacheValue{
		startTime: startTime,
		endTime:   endTime,
		expiresAt: now.Add(tokenPeakRankingCacheTTL),
		updatedAt: updatedAt,
		rankings:  append([]model.TokenRankingTotal(nil), rankings...),
	}
	tokenPeakRankingCacheMu.Unlock()
	return rankings, updatedAt, nil
}

func invalidateTokenPeakRankingCache() {
	tokenPeakRankingCacheMu.Lock()
	tokenPeakRankingCache = tokenPeakRankingCacheValue{}
	tokenPeakRankingCacheMu.Unlock()
}

func GetTokenPeakRecords() (dto.TokenPeakRecords, error) {
	var records dto.TokenPeakRecords
	highest, err := model.GetHighestTokenRankingDay()
	if err != nil {
		return records, err
	}
	if highest != nil {
		records.HighestDailyTokens = dto.TokenPeakHighestDailyRecord{
			RankingName:    highest.ChampionName,
			ChampionTokens: highest.ChampionTokens,
			Date:           highest.RankingDate,
		}
	}
	most, err := model.GetMostTokenRankingChampionships()
	if err != nil {
		return records, err
	}
	if most != nil {
		records.MostChampionships = dto.TokenPeakChampionshipRecord{
			RankingName:   most.ChampionName,
			ChampionCount: most.ChampionCount,
		}
	}
	days, err := model.ListTokenRankingChampionDays()
	if err != nil {
		return records, err
	}
	records.LongestStreak = longestTokenPeakStreak(days)
	return records, nil
}

func longestTokenPeakStreak(days []model.TokenRankingDay) dto.TokenPeakStreakRecord {
	var best dto.TokenPeakStreakRecord
	bestUserID := math.MaxInt
	currentUserID := 0
	currentName := ""
	currentLength := 0
	var previousDate time.Time
	for _, day := range days {
		date, err := time.ParseInLocation("2006-01-02", day.RankingDate, tokenPeakLocation)
		if err != nil {
			continue
		}
		consecutive := currentUserID == day.ChampionUserID && !previousDate.IsZero() && date.Equal(previousDate.AddDate(0, 0, 1))
		if consecutive {
			currentLength++
		} else {
			currentUserID = day.ChampionUserID
			currentName = day.ChampionName
			currentLength = 1
		}
		previousDate = date
		if currentLength > best.StreakDays || (currentLength == best.StreakDays && currentUserID < bestUserID) {
			best = dto.TokenPeakStreakRecord{RankingName: currentName, StreakDays: currentLength}
			bestUserID = currentUserID
		}
	}
	return best
}

func StartTokenPeakSettlementTask() {
	tokenPeakSettlementOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(runTokenPeakSettlementScheduler)
	})
}

func runTokenPeakSettlementScheduler() {
	logger.LogInfo(context.Background(), "token peak daily settlement task started")
	retryTokenPeakSettlement(func() error {
		return runTokenPeakSettlementOnce(time.Now())
	}, time.Sleep)

	for {
		nextRun := nextTokenPeakSettlement(time.Now())
		timer := time.NewTimer(time.Until(nextRun))
		<-timer.C
		retryTokenPeakSettlement(func() error {
			return runTokenPeakSettlementOnce(time.Now())
		}, time.Sleep)
	}
}

func retryTokenPeakSettlement(run func() error, wait func(time.Duration)) error {
	var lastErr error
	totalAttempts := tokenPeakSettlementRetries + 1
	for attempt := 1; attempt <= totalAttempts; attempt++ {
		if err := run(); err != nil {
			lastErr = err
			logger.LogWarn(context.Background(), fmt.Sprintf("token peak settlement attempt %d/%d failed: %v", attempt, totalAttempts, err))
			if attempt < totalAttempts {
				wait(tokenPeakSettlementRetryDelay)
			}
			continue
		}
		if attempt > 1 {
			logger.LogInfo(context.Background(), fmt.Sprintf("token peak settlement succeeded on attempt %d/%d", attempt, totalAttempts))
		}
		return nil
	}
	return lastErr
}

func runTokenPeakSettlementOnce(now time.Time) error {

	setting := operation_setting.GetTokenPeakSetting()
	if !setting.Enabled {
		return nil
	}
	todayStart, _ := tokenPeakDayRange(now)
	settlementTime := todayStart.Add(time.Duration(tokenPeakSettlementHour)*time.Hour + time.Duration(tokenPeakSettlementMinute)*time.Minute)
	if now.Before(settlementTime) {
		return nil
	}
	dayStart := todayStart.AddDate(0, 0, -1)
	dayEnd := todayStart
	if setting.StartedAt > 0 {
		activityStart, _ := tokenPeakDayRange(time.Unix(setting.StartedAt, 0))
		if dayStart.Before(activityStart) {
			return nil
		}
	}

	rankings, err := model.GetTokenRankingTotals(dayStart.Unix(), dayEnd.Unix(), setting.RewardCount)
	if err != nil {
		return fmt.Errorf("query rankings for %s: %w", dayStart.Format("2006-01-02"), err)
	}
	day := model.TokenRankingDay{
		RankingDate: dayStart.Format("2006-01-02"),
		RewardCount: setting.RewardCount,
		SettledAt:   now.Unix(),
	}
	if len(rankings) > 0 {
		day.ChampionUserID = rankings[0].UserID
		day.ChampionName = rankings[0].RankingName
		day.ChampionTokens = rankings[0].TotalTokens
	}
	entries := tokenPeakSettlementEntries(rankings, setting.Rewards, setting.MinimumDailySpendUSD)
	created, awards, err := model.SettleTokenRankingDay(day, entries)
	if err != nil {
		return fmt.Errorf("settle %s: %w", day.RankingDate, err)
	}
	if !created {
		return nil
	}
	for _, award := range awards {
		if err := model.InvalidateUserCache(award.UserID); err != nil {
			logger.LogWarn(context.Background(), fmt.Sprintf("token peak user cache invalidation failed for user %d: %v", award.UserID, err))
		}
		if award.AwardedQuota > 0 {
			model.RecordLog(award.UserID, model.LogTypeSystem, common.NewMessage("Token leaderboard rank {{rank}} reward: {{quota}}", map[string]any{"rank": award.Position, "quota": logger.FormatQuota(award.AwardedQuota)}))
		}
	}
	logger.LogInfo(context.Background(), fmt.Sprintf("token peak settlement completed for %s: rankings=%d rewards=%d", day.RankingDate, len(rankings), len(awards)))
	return nil
}

func tokenPeakDayRange(now time.Time) (time.Time, time.Time) {
	local := now.In(tokenPeakLocation)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, tokenPeakLocation)
	return start, start.AddDate(0, 0, 1)
}

func nextTokenPeakSettlement(now time.Time) time.Time {
	start, _ := tokenPeakDayRange(now)
	settlement := start.Add(time.Duration(tokenPeakSettlementHour)*time.Hour + time.Duration(tokenPeakSettlementMinute)*time.Minute)
	if !now.Before(settlement) {
		settlement = settlement.AddDate(0, 0, 1)
	}
	return settlement
}
