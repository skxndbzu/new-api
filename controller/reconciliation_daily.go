package controller

import (
	"cmp"
	"encoding/csv"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type accountStatementView struct {
	model.ReconciliationStatement
	model.ReconciliationAmounts
}

func ReconciliationChannelBalances(c *gin.Context) {
	db := model.DB.WithContext(c.Request.Context())
	var channels []struct {
		ID                 int     `json:"id"`
		Name               string  `json:"name"`
		Type               int     `json:"-"`
		Balance            float64 `json:"balance"`
		BalanceUpdatedTime int64   `json:"balance_updated_time"`
		Unit               string  `json:"unit" gorm:"-"`
	}
	if err := db.Model(&model.Channel{}).Select("id", "name", "type", "balance", "balance_updated_time").Order("id").Find(&channels).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	for i := range channels {
		switch channels[i].Type {
		case constant.ChannelTypeSub2API, constant.ChannelTypeNewAPI, constant.ChannelTypeDeepSeek,
			constant.ChannelTypeMoonshot, constant.ChannelTypeOpenRouter, constant.ChannelTypeOpenAI, constant.ChannelTypeCustom:
			channels[i].Unit = "USD"
		case constant.ChannelTypeSiliconFlow:
			channels[i].Unit = "CNY"
		}
	}
	latestSources := db.Model(&model.ReconciliationSource{}).Select("MAX(id)").Group("account")
	latestSnapshots := db.Model(&model.ReconciliationSnapshot{}).Select("MAX(id)").Where("source_id IN (?) AND mode = ?", latestSources, "sub2api_wallet").Group("channel_id")
	var snapshots []model.ReconciliationSnapshot
	if err := db.Where("id IN (?)", latestSnapshots).Find(&snapshots).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"channels": channels, "wallet_snapshots": snapshots})
}

func ReconciliationDaily(c *gin.Context) {
	zone := time.FixedZone("Asia/Shanghai", 8*3600)
	day := c.DefaultQuery("day", time.Now().In(zone).AddDate(0, 0, -1).Format(time.DateOnly))
	start, err := time.ParseInLocation(time.DateOnly, day, zone)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid date"))
		return
	}
	db := model.DB.WithContext(c.Request.Context())
	end := start.AddDate(0, 0, 1)
	evidence, err := model.ReconciliationEvidenceForDay(db, start)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channels, err := model.ReconciliationChannelUsage(c.Request.Context(), model.LOG_DB, start.Unix(), end.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var inventory []model.Channel
	if err := db.Select("id", "name", "created_time").Find(&inventory).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	logged := make(map[int]bool, len(channels))
	for _, row := range channels {
		logged[row.Channel] = true
	}
	names := make(map[int]string, len(inventory))
	for _, ch := range inventory {
		if !logged[ch.Id] {
			if ch.CreatedTime >= end.Unix() {
				continue
			}
			channels = append(channels, model.ReconciliationChannelDay{Channel: ch.Id})
		}
		names[ch.Id] = ch.Name
	}
	slices.SortFunc(channels, func(a, b model.ReconciliationChannelDay) int { return cmp.Compare(a.Channel, b.Channel) })
	quotaPerUSD := common.QuotaPerUnit
	latest := db.Model(&model.ReconciliationStatement{}).Select("MAX(id)").Where("day = ?", day).Group("account")
	var statements []model.ReconciliationStatement
	if err = db.Where("id IN (?)", latest).Order("account").Find(&statements).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	accounts := make([]accountStatementView, 0, len(statements))
	income, businessCost, profit := decimal.Zero, decimal.Zero, decimal.Zero
	coveredAccounts := 0
	for _, statement := range statements {
		amounts, err := statement.Amounts()
		if err != nil {
			common.ApiError(c, err)
			return
		}
		accounts = append(accounts, accountStatementView{statement, amounts})
		if amounts.Profit != "" {
			income = income.Add(decimal.RequireFromString(statement.BusinessIncomeCNY))
			businessCost = businessCost.Add(decimal.RequireFromString(amounts.BusinessCost))
			profit = profit.Add(decimal.RequireFromString(amounts.Profit))
			coveredAccounts++
		}
	}
	if c.Query("format") == "csv" {
		c.Header("Content-Type", "text/csv; charset=utf-8")
		c.Header("Content-Disposition", "attachment; filename=reconciliation-"+day+".csv")
		writer := csv.NewWriter(c.Writer)
		records := [][]string{{"day", "account", "unit", "usage", "cost_cny", "operating_income_cny", "operating_cost_cny", "profit_cny", "revision",
			"opening", "closing", "net_credit", "unit_cost_cny", "private_cost_cny", "test_cost_cny", "unassigned_cost_cny", "margin_percent", "channels", "evidence"}}
		for _, a := range accounts {
			records = append(records, []string{day, csvText(a.Account), csvText(a.Unit), a.Usage, a.Cost, a.BusinessIncomeCNY, a.BusinessCost, a.Profit, strconv.Itoa(a.Revision),
				a.Opening, a.Closing, a.NetCredit, a.UnitCostCNY, a.PrivateCostCNY, a.TestCostCNY, a.UnassignedCostCNY, a.Margin, csvText(a.Channels), csvText(a.Evidence)})
		}
		records = append(records, []string{}, []string{"day", "channel", "requests", "charge_quota", "test_requests", "test_quota", "errors", "channel_name", "charge_usd", "test_usd"})
		for _, r := range channels {
			row := []string{day, strconv.Itoa(r.Channel), strconv.FormatInt(r.Requests, 10), strconv.FormatInt(r.ChargeQuota, 10), strconv.FormatInt(r.TestRequests, 10), strconv.FormatInt(r.TestQuota, 10), strconv.FormatInt(r.Errors, 10), csvText(names[r.Channel]), "", ""}
			if quotaPerUSD > 0 {
				divisor := decimal.NewFromFloat(quotaPerUSD)
				row[8] = decimal.NewFromInt(r.ChargeQuota).Div(divisor).String()
				row[9] = decimal.NewFromInt(r.TestQuota).Div(divisor).String()
			}
			records = append(records, row)
		}
		records = append(records, []string{}, []string{"day", "account", "mode", "status", "opening", "opening_observed_at", "closing", "closing_observed_at", "measured_usage", "unit"})
		for _, item := range evidence {
			r := []string{day, csvText(item.Account), item.Mode, item.Status, "", "", "", "", "", ""}
			if item.Opening != nil {
				r[4] = *item.Opening.Amount
				r[5] = strconv.FormatInt(item.Opening.ObservedAt, 10)
				r[9] = item.Opening.Unit
			}
			if item.Closing != nil {
				r[6] = *item.Closing.Amount
				r[7] = strconv.FormatInt(item.Closing.ObservedAt, 10)
				r[9] = item.Closing.Unit
			}
			if item.Usage != nil {
				r[8] = *item.Usage
			}
			records = append(records, r)
		}
		writer.WriteAll(records)
		return
	}
	buckets, err := model.WalletDayBuckets(db, start.Unix(), end.Unix())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var coverage struct {
		FirstRecordedAt int64 `json:"first_recorded_at"`
		LastCheckedAt   int64 `json:"last_checked_at"`
	}
	if err = db.Model(&model.WalletMovement{}).Select("COALESCE(MIN(recorded_at),0) AS first_recorded_at").Scan(&coverage.FirstRecordedAt).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	if err = db.Model(&model.WalletMovement{}).Where("recorded_at >= ? AND recorded_at < ?", start.Unix(), end.Unix()).
		Select("COALESCE(MAX(checked_at),0)").Scan(&coverage.LastCheckedAt).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	totals := gin.H{"covered_accounts": coveredAccounts}
	if coveredAccounts > 0 {
		totals["income_cny"], totals["business_cost_cny"], totals["profit_cny"] = income.String(), businessCost.String(), profit.String()
	}
	common.ApiSuccess(c, gin.H{"day": day, "wallet": buckets, "channels": channels, "channel_names": names, "quota_per_usd": quotaPerUSD, "accounts": accounts, "upstream_evidence": evidence, "wallet_coverage": coverage, "totals": totals})
}

func ReconciliationStatementHistory(c *gin.Context) {
	day, account := c.Query("day"), strings.TrimSpace(c.Query("account"))
	before, err := strconv.ParseInt(c.DefaultQuery("before_revision", "0"), 10, 64)
	if _, dateErr := time.Parse(time.DateOnly, day); dateErr != nil || err != nil || before < 0 || account == "" || len(account) > 96 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	query := model.DB.WithContext(c.Request.Context()).Where("day = ? AND account = ?", day, account)
	if before > 0 {
		query = query.Where("revision < ?", before)
	}
	rows := make([]model.ReconciliationStatement, 0)
	if err = query.Order("revision DESC").Limit(51).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	next := 0
	if len(rows) > 50 {
		rows = rows[:50]
		next = rows[49].Revision
	}
	common.ApiSuccess(c, gin.H{"rows": rows, "next_cursor": next})
}

func csvText(value string) string {
	if strings.ContainsAny(value, "\r\n\t") || strings.HasPrefix(strings.TrimLeft(value, " "), "=") || strings.HasPrefix(strings.TrimLeft(value, " "), "+") || strings.HasPrefix(strings.TrimLeft(value, " "), "-") || strings.HasPrefix(strings.TrimLeft(value, " "), "@") {
		return "'" + value
	}
	return value
}

func ReconciliationSaveStatement(c *gin.Context) {
	var req model.ReconciliationStatement
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	if err := req.SaveRevision(c.Request.Context(), model.DB, c.GetInt("id")); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, req)
}

func ReconciliationAlerts(c *gin.Context) {
	before, err := strconv.ParseInt(c.DefaultQuery("before_id", "0"), 10, 64)
	if err != nil || before < 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	q := model.DB.WithContext(c.Request.Context())
	if before > 0 {
		q = q.Where("id < ?", before)
	}
	if status := c.Query("status"); status != "" {
		q = q.Where("review_status = ?", status)
	}
	var rows []model.ReconciliationAlert
	if err = q.Order("id DESC").Limit(101).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	next := int64(0)
	if len(rows) > 100 {
		rows = rows[:100]
		next = rows[99].ID
	}
	common.ApiSuccess(c, gin.H{"rows": rows, "next_cursor": next})
}

// The first final disposition is immutable so a second reviewer cannot silently
// overwrite its author or evidence. Delivery state is managed by the mail task.
func ReconciliationReviewAlert(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	var req struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err != nil || id < 1 || c.ShouldBindJSON(&req) != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	note := strings.TrimSpace(req.Note)
	if (req.Status != "resolved" && req.Status != "dismissed") || note == "" || len([]rune(note)) > 512 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	result := model.DB.WithContext(c.Request.Context()).Model(&model.ReconciliationAlert{}).
		Where("id = ? AND review_status = ? AND reason <> ?", id, "open", "daily_digest").
		Updates(map[string]any{"review_status": req.Status, "review_note": note, "reviewed_by": c.GetInt("id"), "reviewed_at": time.Now().Unix()})
	if result.Error != nil {
		common.ApiError(c, result.Error)
		return
	}
	if result.RowsAffected == 0 {
		common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("Please refresh and try again"))
		return
	}
	common.ApiSuccess(c, nil)
}

func ReconciliationSettings(c *gin.Context) {
	recipient, err := reconciliationRecipient(c.Request.Context())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"recipient": recipient})
}

func ReconciliationSaveSettings(c *gin.Context) {
	var req struct {
		Recipient string `json:"recipient"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return
	}
	recipient := strings.TrimSpace(req.Recipient)
	address, err := mail.ParseAddress(recipient)
	if err != nil || address.Address != recipient || len(recipient) > 254 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid email address"))
		return
	}
	if err := model.DB.WithContext(c.Request.Context()).Save(&model.Option{Key: reconciliationRecipientOption, Value: recipient}).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"recipient": recipient})
}
