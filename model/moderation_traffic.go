package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
)

type ModerationUserTraffic struct {
	ChannelID int
	ModelName string
	Requests  int64
}

// GetModerationUserTraffic uses successful, logged user-token requests. Test
// events have no user token. Scope counts are not moderation attempt counters.
func GetModerationUserTraffic(ctx context.Context, start, end int64) ([]ModerationUserTraffic, error) {
	var rows []ModerationUserTraffic
	if !common.LogConsumeEnabled {
		return nil, errors.New("consume logs are disabled")
	}
	// Deduplicate by request ID across channels as well as within one channel.
	requests := LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("request_id, MIN(channel_id) AS channel_id, MIN(model_name) AS model_name").
		Where("created_at BETWEEN ? AND ? AND type = ? AND token_id > 0 AND channel_id > 0 AND request_id <> ?", start, end, LogTypeConsume, "").
		Group("request_id")
	err := LOG_DB.WithContext(ctx).Table("(?) AS traffic", requests).
		Select("channel_id, model_name, COUNT(*) AS requests").Group("channel_id, model_name").Scan(&rows).Error
	return rows, err
}
