package requestmoderation

import (
	"context"
	"time"

	"gorm.io/gorm"
)

type Dashboard struct {
	Start          int64          `json:"start"`
	End            int64          `json:"end"`
	BucketSeconds  int64          `json:"bucket_seconds"`
	LastRequest    int64          `json:"last_request"`
	LastCompletion int64          `json:"last_completion"`
	Enqueued       int64          `json:"enqueued"`
	Completed      int64          `json:"completed"`
	Failed         int64          `json:"failed"`
	Uncertain      int64          `json:"uncertain"`
	TodayUsage     ReviewUsage    `json:"today_usage"`
	Failures       []Distribution `json:"failures"`
	Verdicts       []Distribution `json:"verdicts"`
	Trend          []ReviewBucket `json:"trend"`
}

type ReviewUsage struct {
	InputTokens  int64 `json:"input_tokens"`
	OutputTokens int64 `json:"output_tokens"`
	TotalTokens  int64 `json:"total_tokens"`
}

type ReviewBucket struct {
	Time      int64 `json:"time"`
	Completed int64 `json:"completed"`
	Failed    int64 `json:"failed"`
}

var beijingTime = time.FixedZone("Asia/Shanghai", 8*60*60)

// Dashboard counts tasks once for the selected period and reports model usage
// separately by the time each attempt was recorded, starting at Beijing midnight.
func (s *Store) Dashboard(ctx context.Context, now time.Time, hours int) (Dashboard, error) {
	end := now.Unix()
	start := end - int64(hours)*3600
	step := int64(3600)
	if hours > 24 {
		step = 86400
	}
	result := Dashboard{
		Start: start, End: end, BucketSeconds: step,
		Failures: []Distribution{}, Verdicts: []Distribution{}, Trend: []ReviewBucket{},
	}
	db := s.DB.WithContext(ctx)
	year, month, day := now.In(beijingTime).Date()
	midnight := time.Date(year, month, day, 0, 0, 0, 0, beijingTime).Unix()
	if err := db.Model(&History{}).Where("created_at BETWEEN ? AND ?", midnight, end).
		Where("kind IN ?", []string{"machine", "failure", "stale_attempt"}).
		Select("COALESCE(SUM(input_tokens), 0) AS input_tokens, COALESCE(SUM(output_tokens), 0) AS output_tokens").
		Scan(&result.TodayUsage).Error; err != nil {
		return result, err
	}
	result.TodayUsage.TotalTokens = result.TodayUsage.InputTokens + result.TodayUsage.OutputTokens
	var latest struct {
		Time int64
	}
	if err := db.Model(&Task{}).Where("is_test = ?", false).
		Select("COALESCE(MAX(created_at), 0) AS time").Scan(&latest).Error; err != nil {
		return result, err
	}
	result.LastRequest = latest.Time
	if err := db.Model(&Task{}).Where("is_test = ? AND created_at >= ? AND created_at <= ?", false, start, end).
		Count(&result.Enqueued).Error; err != nil {
		return result, err
	}
	history := db.Model(&History{}).
		Joins("JOIN request_moderation_tasks AS task ON task.id = request_moderation_history.task_id").
		Where("task.is_test = ?", false).
		Where("(task.status = ? AND kind = ?) OR (task.status = ? AND kind = ?)", "completed", "machine", "failed", "failure")
	if err := history.Session(&gorm.Session{}).Where("task.status = ?", "completed").
		Select("COALESCE(MAX(request_moderation_history.created_at), 0) AS time").
		Scan(&latest).Error; err != nil {
		return result, err
	}
	result.LastCompletion = latest.Time
	final := history.Where("request_moderation_history.created_at BETWEEN ? AND ?", start, end).
		Select("MAX(request_moderation_history.created_at) AS finished_at, task.status, task.verdict, task.error").
		Group("task.id, task.status, task.verdict, task.error")
	var groups []struct {
		Bucket  int64
		Status  string
		Verdict string
		Error   string
		Count   int64
	}
	if err := db.Table("(?) AS final", final).
		Select("finished_at - (finished_at % ?) AS bucket, status, verdict, error, COUNT(*) AS count", step).
		Group("bucket, status, verdict, error").Scan(&groups).Error; err != nil {
		return result, err
	}
	buckets := make(map[int64]ReviewBucket)
	reasons, verdicts := make(map[string]int64), make(map[string]int64)
	for _, row := range groups {
		point := buckets[row.Bucket]
		if row.Status == "completed" {
			point.Completed += row.Count
			result.Completed += row.Count
			verdicts[row.Verdict] += row.Count
			if row.Verdict == "uncertain" {
				result.Uncertain += row.Count
			}
		} else {
			point.Failed += row.Count
			result.Failed += row.Count
			reasons[row.Error] += row.Count
		}
		buckets[row.Bucket] = point
	}
	for bucket := start - start%step; bucket <= end; bucket += step {
		point := buckets[bucket]
		point.Time = bucket
		result.Trend = append(result.Trend, point)
	}
	for name, count := range reasons {
		result.Failures = append(result.Failures, Distribution{Name: name, Count: count})
	}
	for name, count := range verdicts {
		result.Verdicts = append(result.Verdicts, Distribution{Name: name, Count: count})
	}
	return result, nil
}
