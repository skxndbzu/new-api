package model

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Each revision is immutable. The same upstream wallet has a single statement
// per day, even when multiple channels draw on it.
type ReconciliationStatement struct {
	ID                int64  `gorm:"primaryKey" json:"id"`
	Day               string `gorm:"size:10;uniqueIndex:idx_recon_statement,priority:1" json:"day"`
	Account           string `gorm:"size:96;uniqueIndex:idx_recon_statement,priority:2" json:"account"`
	Revision          int    `gorm:"uniqueIndex:idx_recon_statement,priority:3" json:"revision"`
	Channels          string `gorm:"type:text" json:"channels"`
	Unit              string `gorm:"size:24" json:"unit"`
	Opening           string `gorm:"size:48" json:"opening"`
	Closing           string `gorm:"size:48" json:"closing"`
	NetCredit         string `gorm:"size:48" json:"net_credit"`
	UnitCostCNY       string `gorm:"size:48" json:"unit_cost_cny"`
	BusinessIncomeCNY string `gorm:"size:48" json:"business_income_cny"`
	PrivateCostCNY    string `gorm:"size:48" json:"private_cost_cny"`
	TestCostCNY       string `gorm:"size:48" json:"test_cost_cny"`
	UnassignedCostCNY string `gorm:"size:48" json:"unassigned_cost_cny"`
	Evidence          string `gorm:"size:384" json:"evidence"`
	OperatorID        int    `json:"operator_id"`
	CreatedAt         int64  `json:"created_at"`
}
type ReconciliationAmounts struct {
	Usage        string `json:"usage"`
	Cost         string `json:"cost_cny"`
	BusinessCost string `json:"business_cost_cny"`
	Profit       string `json:"profit_cny"`
	Margin       string `json:"margin_percent"`
}

func (s ReconciliationStatement) Amounts() (ReconciliationAmounts, error) {
	var result ReconciliationAmounts
	fields := []string{s.Opening, s.Closing, s.NetCredit, s.UnitCostCNY, s.BusinessIncomeCNY, s.PrivateCostCNY, s.TestCostCNY, s.UnassignedCostCNY}
	values := make([]decimal.Decimal, len(fields))
	for i, raw := range fields {
		if raw == "" && i >= 3 {
			continue
		}
		if raw == "" || len(raw) > 32 || strings.ContainsAny(raw, "eE") {
			return result, errors.New("Invalid statement amount")
		}
		v, err := decimal.NewFromString(raw)
		if err != nil || v.Exponent() < -12 || (i >= 3 && v.IsNegative()) {
			return result, errors.New("Invalid statement amount")
		}
		values[i] = v
	}
	usage := values[0].Add(values[2]).Sub(values[1])
	result.Usage = usage.String()
	if s.UnitCostCNY == "" {
		return result, nil
	}
	cost := usage.Mul(values[3])
	result.Cost = cost.String()
	if s.PrivateCostCNY == "" || s.TestCostCNY == "" || s.UnassignedCostCNY == "" {
		return result, nil
	}
	businessCost := cost.Sub(values[5]).Sub(values[6]).Sub(values[7])
	if businessCost.IsNegative() && !cost.IsNegative() {
		return result, errors.New("Allocated costs exceed total cost")
	}
	result.BusinessCost = businessCost.String()
	if s.BusinessIncomeCNY != "" {
		profit := values[4].Sub(businessCost)
		result.Profit = profit.String()
		if values[4].IsPositive() {
			result.Margin = profit.Mul(decimal.NewFromInt(100)).DivRound(values[4], 2).String()
		}
	}
	return result, nil
}

func (s *ReconciliationStatement) SaveRevision(ctx context.Context, db *gorm.DB, operator int) error {
	if _, err := time.Parse(time.DateOnly, s.Day); err != nil {
		return err
	}
	s.Account = strings.TrimSpace(s.Account)
	s.Unit = strings.TrimSpace(s.Unit)
	s.Evidence = strings.TrimSpace(s.Evidence)
	if s.Account == "" || len(s.Account) > 96 || s.Unit == "" || len(s.Unit) > 24 || s.Evidence == "" || len(s.Evidence) > 384 || len(s.Channels) > 2048 || s.Revision < 0 || s.Revision >= math.MaxInt32 {
		return errors.New("Invalid statement")
	}
	ids := map[int]bool{}
	for id := range strings.SplitSeq(s.Channels, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(id))
		if err != nil || n <= 0 || ids[n] {
			return errors.New("Invalid channel list")
		}
		ids[n] = true
	}
	if _, err := s.Amounts(); err != nil {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var latest int
		if err := tx.Model(&ReconciliationStatement{}).Select("COALESCE(MAX(revision),0)").Where("day = ? AND account = ?", s.Day, s.Account).Scan(&latest).Error; err != nil {
			return err
		}
		if latest != s.Revision {
			return fmt.Errorf("Statement was updated; refresh before saving")
		}
		next := *s
		next.ID = 0
		next.Revision++
		next.OperatorID = operator
		next.CreatedAt = time.Now().Unix()
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		*s = next
		return nil
	})
}

type ReconciliationChannelDay struct {
	Channel      int   `json:"channel"`
	Requests     int64 `json:"requests"`
	ChargeQuota  int64 `json:"charge_quota"`
	TestRequests int64 `json:"test_requests"`
	TestQuota    int64 `json:"test_quota"`
	Errors       int64 `json:"errors"`
}

func ReconciliationChannelUsage(ctx context.Context, db *gorm.DB, start, end int64) ([]ReconciliationChannelDay, error) {
	const probe = "type = 2 AND token_id = 0 AND token_name = 'Model test' AND content = 'Model test'"
	rows := make([]ReconciliationChannelDay, 0)
	err := db.WithContext(ctx).Model(&Log{}).Where("created_at >= ? AND created_at < ? AND type IN ? AND channel_id > 0", start, end, []int{LogTypeConsume, LogTypeError}).
		Select("channel_id AS channel, SUM(CASE WHEN type = 2 THEN 1 ELSE 0 END) AS requests, SUM(CASE WHEN type = 2 THEN quota ELSE 0 END) AS charge_quota, SUM(CASE WHEN " + probe + " THEN 1 ELSE 0 END) AS test_requests, SUM(CASE WHEN " + probe + " THEN quota ELSE 0 END) AS test_quota, SUM(CASE WHEN type = 5 THEN 1 ELSE 0 END) AS errors").
		Group("channel_id").Order("channel_id").Scan(&rows).Error
	for i := range rows {
		rows[i].Requests -= rows[i].TestRequests
		rows[i].ChargeQuota -= rows[i].TestQuota
	}
	return rows, err
}
