package controller

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Persist only fixed status codes. Upstream bodies and transport errors may contain secrets.
func observeReconciliationSource(ctx context.Context, channel *model.Channel, mode string) (*string, string) {
	path := "/api/usage/token/"
	if mode == "sub2api_wallet" || mode == "sub2api_meter" {
		path = "/v1/usage"
	}
	if channel.ChannelInfo.IsMultiKey || channel.Key == "" {
		return nil, "key_unavailable"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(channel.GetBaseURL(), "/")+path, nil)
	if err != nil {
		return nil, "invalid_endpoint"
	}
	req.Header = GetAuthHeader(channel.Key)
	settings := channel.GetSetting()
	base, err := service.GetHttpClientWithProxySettings(settings.Proxy, settings)
	if err != nil {
		return nil, "connection_failed"
	}
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return nil, "connection_failed"
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Sprintf("http_%d", resp.StatusCode)
	}
	const limit = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(body) > limit {
		return nil, "invalid_response"
	}
	var usage struct {
		Code         bool             `json:"code"`
		Valid        *bool            `json:"isValid"`
		Subscription *json.RawMessage `json:"subscription"`
		Balance      *json.Number     `json:"balance"`
		Data         struct {
			Used  *json.Number `json:"total_used"`
			Owner struct {
				Available *json.Number `json:"total_available"`
			} `json:"user_quota"`
		} `json:"data"`
	}
	if common.Unmarshal(body, &usage) != nil {
		return nil, "invalid_response"
	}
	var amount *json.Number
	switch mode {
	case "sub2api_wallet", "sub2api_meter":
		if usage.Valid != nil && !*usage.Valid {
			return nil, "key_unavailable"
		}
		if usage.Subscription != nil {
			if mode == "sub2api_wallet" {
				return nil, "subscription"
			}
			var subscription struct {
				Daily *json.Number `json:"daily_usage_usd"`
			}
			if common.Unmarshal(*usage.Subscription, &subscription) != nil || subscription.Daily == nil {
				return nil, "subscription"
			}
			mode = "subscription_daily"
			amount = subscription.Daily
		} else {
			amount = usage.Balance
		}
	case "newapi_wallet", "newapi_key_usage":
		if !usage.Code {
			return nil, "upstream_rejected"
		}
		amount = usage.Data.Owner.Available
		if mode == "newapi_key_usage" {
			amount = usage.Data.Used
		}
	default:
		return nil, "unsupported"
	}
	if amount == nil {
		return nil, "missing_field"
	}
	raw := amount.String()
	if len(raw) > 32 || strings.ContainsAny(raw, "eE") {
		return nil, "invalid_amount"
	}
	n, err := decimal.NewFromString(raw)
	if err != nil || n.Exponent() < -12 || ((mode == "newapi_key_usage" || mode == "subscription_daily") && n.IsNegative()) {
		return nil, "invalid_amount"
	}
	value := n.String()
	if mode == "subscription_daily" {
		return &value, "subscription_daily"
	}
	return &value, "observed"
}

type reconciliationSnapshotTask struct{}

func (reconciliationSnapshotTask) Type() string            { return "reconciliation_snapshots" }
func (reconciliationSnapshotTask) Enabled() bool           { return true }
func (reconciliationSnapshotTask) Interval() time.Duration { return time.Minute }
func (reconciliationSnapshotTask) NewPayload() any         { return nil }
func (reconciliationSnapshotTask) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	n, err := collectReconciliationSnapshots(ctx, time.Now())
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runnerID, status, map[string]int{"observed": n}, err)
}

func collectReconciliationSnapshots(ctx context.Context, now time.Time) (int, error) {
	db := model.DB.WithContext(ctx)
	// Explicit sources, including ones subsequently switched to manual, take precedence.
	known := db.Model(&model.ReconciliationSource{}).Select("channel_id").Where("channel_id > 0")
	var candidates []model.Channel
	if err := db.Select("id", "type", "channel_info").Where("status = ? AND type IN ? AND id NOT IN (?)",
		common.ChannelStatusEnabled, []int{constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API, constant.ChannelTypeOpenAI, constant.ChannelTypeAnthropic}, known).
		Find(&candidates).Error; err != nil {
		return 0, err
	}
	for _, channel := range candidates {
		if channel.ChannelInfo.IsMultiKey {
			continue
		}
		mode := "compatible"
		if channel.Type == constant.ChannelTypeNewAPI {
			mode = "newapi_key_usage"
		}
		if channel.Type == constant.ChannelTypeSub2API {
			mode = "sub2api_wallet"
		}
		// Negative IDs reserve an idempotent source per channel. Operator revisions use positive IDs.
		source := model.ReconciliationSource{ID: -int64(channel.Id), Account: fmt.Sprintf("channel/%d", channel.Id),
			ChannelID: channel.Id, Mode: mode}
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&source).Error; err != nil {
			return 0, err
		}
	}
	latest := db.Model(&model.ReconciliationSource{}).Select("MAX(id)").Group("account")
	slot := now.Truncate(15 * time.Minute).Unix()
	done := db.Model(&model.ReconciliationSnapshot{}).Select("source_id").Where("slot = ?", slot)
	overrides := db.Model(&model.ReconciliationSource{}).Select("channel_id").Where("id > 0 AND channel_id > 0")
	var sources []model.ReconciliationSource
	if err := db.Where("id IN (?) AND mode <> ? AND id NOT IN (?) AND (id > 0 OR channel_id NOT IN (?))", latest, "manual", done, overrides).Order("id").Limit(20).Find(&sources).Error; err != nil {
		return 0, err
	}
	observed := 0
	for _, source := range sources {
		if err := ctx.Err(); err != nil {
			return observed, err
		}
		channel, err := model.GetChannelById(source.ChannelID, true)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return observed, err
		}
		snap := model.ReconciliationSnapshot{SourceID: source.ID, Slot: slot, Account: source.Account, ChannelID: source.ChannelID, Mode: source.Mode, Unit: "quota", Status: "channel_missing"}
		if source.Mode == "sub2api_wallet" {
			snap.Unit = "USD"
		}
		if err == nil {
			snap.Identity = fmt.Sprintf("%x", sha256.Sum256([]byte(channel.GetBaseURL()+"\x00"+channel.Key)))
			if source.ID < 0 && (channel.Status != common.ChannelStatusEnabled || (source.Mode == "compatible" && channel.Type != constant.ChannelTypeOpenAI && channel.Type != constant.ChannelTypeAnthropic) || (source.Mode == "sub2api_wallet" && channel.Type != constant.ChannelTypeSub2API) || (source.Mode == "newapi_key_usage" && channel.Type != constant.ChannelTypeNewAPI)) {
				snap.Status = "channel_changed"
			} else {
				requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if source.Mode == "compatible" {
					snap.Mode = "newapi_key_usage"
					snap.Amount, snap.Status = observeReconciliationSource(requestCtx, channel, snap.Mode)
					if snap.Status == "http_404" || snap.Status == "http_405" {
						snap.Mode, snap.Unit = "sub2api_wallet", "USD"
						snap.Amount, snap.Status = observeReconciliationSource(requestCtx, channel, "sub2api_meter")
						if snap.Status == "subscription_daily" {
							snap.Mode, snap.Status = "subscription_daily", "observed"
						}
					}
				} else {
					snap.Amount, snap.Status = observeReconciliationSource(requestCtx, channel, source.Mode)
				}
				cancel()
			}
		}
		if err := ctx.Err(); err != nil {
			return observed, err
		}
		snap.ObservedAt = time.Now().Unix()
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&snap).Error; err != nil {
			return observed, err
		}
		if snap.Amount != nil {
			observed++
		}
	}
	return observed, nil
}

func ReconciliationSources(c *gin.Context) {
	db := model.DB.WithContext(c.Request.Context())
	var sources []model.ReconciliationSource
	latest := db.Model(&model.ReconciliationSource{}).Select("MAX(id)").Group("account")
	if err := db.Where("id IN (?)", latest).Order("account").Find(&sources).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, sources)
}

func ReconciliationSnapshots(c *gin.Context) {
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	day, err := time.ParseInLocation(time.DateOnly, c.DefaultQuery("day", time.Now().In(zone).Format(time.DateOnly)), zone)
	cursor, cursorErr := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if err != nil || cursorErr != nil || cursor < 0 {
		common.ApiErrorStatus(c, 400, common.NewMessage("Invalid parameters"))
		return
	}
	q := model.DB.WithContext(c.Request.Context()).Where("observed_at >= ? AND observed_at < ?", day.Unix(), day.AddDate(0, 0, 1).Unix())
	if account := c.Query("account"); account != "" {
		q = q.Where("account = ?", account)
	}
	if cursor > 0 {
		q = q.Where("id < ?", cursor)
	}
	rows := make([]model.ReconciliationSnapshot, 0)
	if err := q.Order("id DESC").Limit(101).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	var next int64
	if len(rows) > 100 {
		rows = rows[:100]
		next = rows[99].ID
	}
	common.ApiSuccess(c, gin.H{"rows": rows, "next_cursor": next})
}

func ReconciliationSaveSource(c *gin.Context) {
	var input struct {
		Account   string `json:"account"`
		ChannelID int    `json:"channel_id"`
		Mode      string `json:"mode"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		common.ApiErrorStatus(c, 400, common.NewMessage("Invalid parameters"))
		return
	}
	account := strings.TrimSpace(input.Account)
	if account == "" || len(account) > 96 || !slices.Contains([]string{"manual", "newapi_wallet", "newapi_key_usage", "sub2api_wallet"}, input.Mode) {
		common.ApiErrorStatus(c, 400, common.NewMessage("Invalid parameters"))
		return
	}
	if input.Mode != "manual" {
		channel, err := model.GetChannelById(input.ChannelID, false)
		if err != nil || channel.ChannelInfo.IsMultiKey {
			common.ApiErrorStatus(c, 400, common.NewMessage("Invalid channel"))
			return
		}
	}
	source := model.ReconciliationSource{Account: account, ChannelID: input.ChannelID, Mode: input.Mode, OperatorID: c.GetInt("id")}
	if err := model.DB.WithContext(c.Request.Context()).Create(&source).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, source)
}
