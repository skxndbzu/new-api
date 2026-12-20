package controller

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm/clause"
)

type reconciliationTask struct{}

func (reconciliationTask) Type() string            { return "daily_reconciliation" }
func (reconciliationTask) Enabled() bool           { return true }
func (reconciliationTask) Interval() time.Duration { return time.Minute }
func (reconciliationTask) NewPayload() any         { return nil }
func (reconciliationTask) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var total int
	cutoff := time.Now().Add(-5 * time.Minute)
	var err error
	for range 20 {
		var n int
		n, err = model.ReconcileWalletMovements(ctx, model.DB, cutoff, 500)
		total += n
		if err != nil || n < 500 {
			break
		}
	}
	if err == nil {
		_, err = model.ReconcileBatchRefunds(ctx, model.DB, cutoff, 5000)
	}
	if err == nil {
		err = queueReconciliationDigest(ctx, time.Now())
	}
	if err == nil {
		err = deliverReconciliationAlerts(ctx)
	}
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runnerID, status, map[string]int{"checked": total}, err)
}

func deliverReconciliationAlerts(ctx context.Context) error {
	db := model.DB.WithContext(ctx)
	now := time.Now().Unix()
	// A worker may have stopped after the server accepted the message.
	if err := db.Model(&model.ReconciliationAlert{}).Where("delivery = ? AND next_attempt <= ?", "sending", now).Update("delivery", "unknown").Error; err != nil {
		return err
	}
	var alerts []model.ReconciliationAlert
	if err := db.Where("delivery IN ? AND next_attempt <= ?", []string{"pending", "retry"}, now).
		Order(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN reason = ? THEN 1 ELSE 0 END, id", Vars: []any{"daily_digest"}}}).
		Limit(20).Find(&alerts).Error; err != nil || len(alerts) == 0 {
		return err
	}
	recipient, err := reconciliationRecipient(ctx)
	if err != nil {
		return err
	}
	if recipient == "" {
		return fmt.Errorf("reconciliation recipient is not configured")
	}
	for _, alert := range alerts {
		if err := ctx.Err(); err != nil {
			return err
		}
		subject := fmt.Sprintf("【New API 对账】用户 %d 钱包差额 %+d", alert.UserID, alert.Difference)
		body := fmt.Sprintf("用户 %d 的钱包存在差额 %+d（原始额度）。请登录管理后台，按告警编号 %d 查看依据。", alert.UserID, alert.Difference, alert.ID)
		if alert.Reason == "daily_digest" {
			day := strings.TrimPrefix(alert.EventKey, "digest/")
			subject = "【New API 每日对账】" + day
			body, err = reconciliationDigestBody(ctx, day)
			if err != nil {
				return err
			}
		}
		claim := db.Model(&model.ReconciliationAlert{}).Where("id = ? AND delivery IN ?", alert.ID, []string{"pending", "retry"}).Updates(map[string]any{"delivery": "sending", "recipient": recipient, "attempts": alert.Attempts + 1, "next_attempt": now + 300})
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		sendCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		sendErr := common.SendEmailContext(sendCtx, subject, recipient, body)
		cancel()
		updates := map[string]any{"delivery": "sent", "delivered_at": time.Now().Unix(), "next_attempt": 0}
		if sendErr != nil {
			// Only a definite pre-submission failure is safe to retry automatically.
			// SMTP may have accepted DATA even if the subsequent connection failed.
			delay := time.Minute << min(alert.Attempts, 6)
			updates = map[string]any{"delivery": "retry", "next_attempt": now + int64(delay.Seconds())}
			if errors.Is(sendErr, common.ErrSMTPDeliveryUnknown) {
				updates = map[string]any{"delivery": "unknown", "next_attempt": 0}
			}
		}
		if err := db.Model(&model.ReconciliationAlert{}).Where("id = ? AND delivery = ?", alert.ID, "sending").Updates(updates).Error; err != nil {
			return err
		}
		if sendErr != nil {
			return fmt.Errorf("reconciliation email delivery failed for alert %d", alert.ID)
		}
	}
	return nil
}

func queueReconciliationDigest(ctx context.Context, now time.Time) error {
	local := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	if local.Hour() < 8 {
		return nil
	}
	day := local.AddDate(0, 0, -1).Format(time.DateOnly)
	key := "digest/" + day
	db := model.DB.WithContext(ctx)
	var count int64
	if err := db.Model(&model.ReconciliationAlert{}).Where("event_key = ?", key).Count(&count).Error; err != nil || count != 0 {
		return err
	}
	row := model.ReconciliationAlert{EventKey: key, Reason: "daily_digest", CreatedAt: now.Unix(), ReviewStatus: "info", Delivery: "pending"}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_key"}}, DoNothing: true}).Create(&row).Error
}

func reconciliationDigestBody(ctx context.Context, day string) (string, error) {
	start, err := time.ParseInLocation(time.DateOnly, day, time.FixedZone("Asia/Shanghai", 8*3600))
	if err != nil {
		return "", err
	}
	end := start.AddDate(0, 0, 1).Unix()
	db := model.DB.WithContext(ctx)
	var stats struct{ Movements, Excess, Shortfall, Pending int64 }
	buckets, err := model.WalletDayBuckets(db, start.Unix(), end)
	if err != nil {
		return "", err
	}
	for _, b := range buckets {
		if b.Status != "batch_excess_refund" {
			stats.Movements += b.Count
		}
		if b.Status == "" {
			stats.Pending += b.Count
		}
		stats.Excess += b.Excess
		stats.Shortfall += b.Shortfall
	}
	channels, err := model.ReconciliationChannelUsage(ctx, model.LOG_DB, start.Unix(), end)
	if err != nil {
		return "", err
	}
	var requests, tests, quota int64
	for _, r := range channels {
		requests += r.Requests
		tests += r.TestRequests
		quota += r.ChargeQuota
	}
	latest := db.Model(&model.ReconciliationStatement{}).Select("MAX(id)").Where("day = ?", day).Group("account")
	var accounts []model.ReconciliationStatement
	if err = db.Where("id IN (?)", latest).Find(&accounts).Error; err != nil {
		return "", err
	}
	profit := decimal.Zero
	covered := 0
	for _, account := range accounts {
		amounts, err := account.Amounts()
		if err != nil {
			return "", err
		}
		if amounts.Profit != "" {
			value, err := decimal.NewFromString(amounts.Profit)
			if err != nil {
				return "", err
			}
			profit = profit.Add(value)
			covered++
		}
	}
	var first struct{ At int64 }
	if err = db.Model(&model.WalletMovement{}).Select("COALESCE(MIN(recorded_at),0) AS at").Scan(&first).Error; err != nil {
		return "", err
	}
	coverage := "该日有完整起始边界"
	if first.At == 0 || first.At > start.Unix() {
		coverage = "流水覆盖不完整，历史期初待核"
	}
	profitText := "待核"
	if covered > 0 {
		profitText = profit.String() + " 元"
	}
	evidence, err := model.ReconciliationEvidenceForDay(db, start)
	if err != nil {
		return "", err
	}
	sourceSummary := "该日没有自动采集账户。"
	if len(evidence) > 0 {
		var keyUsage, wallet, incomplete int
		for _, row := range evidence {
			switch row.Status {
			case "measured_usage":
				keyUsage++
			case "confirm_net_credits":
				wallet++
			default:
				incomplete++
			}
		}
		sourceSummary = fmt.Sprintf("自动采集账户 %d 个，Key 用量已读取 %d 个，钱包期初和期末已读取、待核充值及调账 %d 个，边界读数缺失或不连续 %d 个。", len(evidence), keyUsage, wallet, incomplete)
	}
	return fmt.Sprintf("北京时间 %s<br>钱包流水 %d 笔，未解释入账 %+d，未解释扣款 %+d，待核 %d 笔。%s。<br>消费记录 %d 笔，额度 %d，渠道测试 %d 次。<br>%s<br>可核算账户毛利 %s，已录账单 %d 份，其中 %d 份有完整毛利。", day, stats.Movements, stats.Excess, stats.Shortfall, stats.Pending, coverage, requests, quota, tests, sourceSummary, profitText, len(accounts), covered), nil
}

const reconciliationRecipientOption = "ReconciliationRecipient"

func reconciliationRecipient(ctx context.Context) (string, error) {
	db := model.DB.WithContext(ctx)
	var opt model.Option
	if err := db.Where(&model.Option{Key: reconciliationRecipientOption}).Limit(1).Find(&opt).Error; err != nil {
		return "", err
	}
	recipient := strings.TrimSpace(opt.Value)
	if recipient == "" {
		var root model.User
		if err := db.Select("email").Where("role = ? AND status = ? AND email <> ''", common.RoleRootUser, common.UserStatusEnabled).Order("id").Limit(1).Find(&root).Error; err != nil {
			return "", err
		}
		recipient = root.Email
	}
	if recipient == "" {
		return "", nil
	}
	address, err := mail.ParseAddress(recipient)
	if err != nil || address.Address != recipient {
		return "", fmt.Errorf("invalid reconciliation recipient")
	}
	return recipient, nil
}
