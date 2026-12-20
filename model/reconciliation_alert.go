package model

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ReconciliationAlert struct {
	ID           int64  `json:"id" gorm:"primaryKey"`
	EventKey     string `json:"event_key" gorm:"size:128;uniqueIndex"`
	MovementID   int64  `json:"movement_id"`
	UserID       int    `json:"user_id" gorm:"index"`
	Reason       string `json:"reason" gorm:"size:64"`
	Difference   int64  `json:"difference"`
	CreatedAt    int64  `json:"created_at" gorm:"index"`
	ReviewStatus string `json:"review_status" gorm:"size:16"`
	ReviewNote   string `json:"review_note" gorm:"size:512"`
	ReviewedBy   int    `json:"reviewed_by"`
	ReviewedAt   int64  `json:"reviewed_at"`
	Delivery     string `json:"delivery" gorm:"size:16;index"`
	Recipient    string `json:"recipient" gorm:"size:254"`
	Attempts     int    `json:"attempts"`
	NextAttempt  int64  `json:"next_attempt"`
	DeliveredAt  int64  `json:"delivered_at"`
}

type walletCheck struct {
	status     string
	reason     string
	difference int64
}

func checkWalletMovement(tx *gorm.DB, m WalletMovement) (walletCheck, error) {
	delta := m.BalanceAfter - m.BalanceBefore
	kind, tail, _ := strings.Cut(m.Source, "/")
	ref, stamp, hasStamp := strings.Cut(tail, "/")
	if kind == "" {
		return walletCheck{"exception", "missing_source", delta}, nil
	}
	var owner, expected int
	var valid bool
	var err error
	switch kind {
	case "relay_batch":
		var net int64
		if err := tx.Model(&WalletBatchMember{}).Select("COALESCE(SUM(delta),0)").Where("user_id = ? AND batch = ?", m.UserID, m.Source).Scan(&net).Error; err != nil {
			return walletCheck{}, err
		}
		if net != delta {
			return walletCheck{"exception", "batch_amount_mismatch", delta - net}, nil
		}
		return walletCheck{"recorded", "relay_batch", 0}, nil
	case "request":
		if !hasStamp || ref == "" || stamp == "" {
			return walletCheck{"exception", "invalid_reference", delta}, nil
		}
		if delta > 0 {
			remaining, err := requestWalletNet(tx, m.UserID, "request/"+ref, m.RecordedAt, m.ID, false)
			if err != nil {
				return walletCheck{}, err
			}
			if remaining > 0 {
				return walletCheck{"exception", "excess_refund", min(remaining, delta)}, nil
			}
		}
		return walletCheck{"recorded", "request", 0}, nil
	case "topup":
		var order TopUp
		id, parseErr := strconv.Atoi(ref)
		if parseErr != nil {
			return walletCheck{"exception", "invalid_reference", delta}, nil
		}
		err = tx.Select("user_id", "credited_quota", "status").First(&order, id).Error
		owner = order.UserId
		valid = order.Status == common.TopUpStatusSuccess && order.CreditedQuota != nil
		if valid {
			expected = *order.CreditedQuota
		}
	case "redemption":
		var r Redemption
		id, parseErr := strconv.Atoi(ref)
		if parseErr != nil {
			return walletCheck{"exception", "invalid_reference", delta}, nil
		}
		err = tx.Unscoped().Select("used_user_id", "quota", "status").First(&r, id).Error
		owner, expected, valid = r.UsedUserId, r.Quota, r.Status == common.RedemptionCodeStatusUsed
	case "checkin":
		var record Checkin
		err = tx.Where("user_id = ? AND checkin_date = ?", m.UserID, ref).First(&record).Error
		owner, expected, valid = record.UserId, record.QuotaAwarded, true
	case "ranking":
		var record TokenRankingReward
		err = tx.Where("user_id = ? AND ranking_date = ?", m.UserID, ref).First(&record).Error
		owner, expected, valid = record.UserID, record.AwardedQuota, true
	case "admin", "affiliate_transfer", "plan_purchase", "credit", "debit", "reserve":
		// These gateway paths record provenance without an independent receipt.
		return walletCheck{"recorded", kind, 0}, nil
	default:
		return walletCheck{"exception", "unknown_source", delta}, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return walletCheck{"exception", "missing_evidence", delta}, nil
	}
	if err != nil {
		return walletCheck{}, err
	}
	if !valid || owner != m.UserID {
		return walletCheck{"exception", "invalid_beneficiary_or_status", delta}, nil
	}
	var earlier int64
	q := tx.Model(&WalletMovement{}).Where("id < ? AND source LIKE ?", m.ID, kind+"/"+ref+"/%")
	if kind == "checkin" || kind == "ranking" {
		q = q.Where("user_id = ?", m.UserID)
	}
	if err = q.Count(&earlier).Error; err != nil {
		return walletCheck{}, err
	}
	if earlier > 0 {
		return walletCheck{"exception", "duplicate_credit", delta}, nil
	}
	if delta != int64(expected) {
		return walletCheck{"exception", "amount_mismatch", delta - int64(expected)}, nil
	}
	return walletCheck{"matched", kind, 0}, nil
}

func ReconcileWalletMovements(ctx context.Context, db *gorm.DB, cutoff time.Time, limit int) (int, error) {
	var rows []WalletMovement
	db = db.WithContext(ctx)
	if err := db.Where("checked_at IS NULL AND recorded_at <= ?", cutoff.Unix()).Order("id").Limit(limit).Find(&rows).Error; err != nil {
		return 0, err
	}
	for idx, m := range rows {
		err := db.Transaction(func(tx *gorm.DB) error {
			result, err := checkWalletMovement(tx, m)
			if err != nil {
				return err
			}
			now := time.Now().Unix()
			update := tx.Model(&WalletMovement{}).Where("id = ? AND checked_at IS NULL", m.ID).Updates(map[string]any{"checked_at": now, "check_status": result.status, "reason": result.reason, "difference": result.difference})
			if update.Error != nil || update.RowsAffected == 0 {
				return update.Error
			}
			if result.status != "exception" {
				return nil
			}
			if result.reason == "excess_refund" {
				parts := strings.SplitN(m.Source, "/", 3)
				return recordRefundException(tx, m.UserID, "request/"+parts[1], m.ID, now)
			}
			return tx.Create(&ReconciliationAlert{EventKey: "movement/" + strconv.FormatInt(m.ID, 10), MovementID: m.ID, UserID: m.UserID, Reason: result.reason, Difference: result.difference, CreatedAt: now, ReviewStatus: "open", Delivery: "pending"}).Error
		})
		if err != nil {
			return idx, err
		}
	}
	return len(rows), nil
}

// Include both persistence modes, since a cache fallback or a deployment can
// split a reserve and its refund across modes and across Beijing business days.
func requestWalletNet(tx *gorm.DB, userID int, reference string, at, id int64, batched bool) (int64, error) {
	var direct, batch int64
	prefix := reference + "/"
	// Timestamps have second precision. Within one second apply debits first,
	// then direct credits by ID, followed by batched credits by ID.
	directQ := tx.Model(&WalletMovement{}).Where("user_id = ? AND substr(source,1,?) = ? AND recorded_at <= ?", userID, len(prefix), prefix, at)
	batchQ := tx.Model(&WalletBatchMember{}).Where("user_id = ? AND reference = ? AND recorded_at <= ?", userID, reference, at)
	if batched {
		batchQ = batchQ.Where("recorded_at < ? OR delta < 0 OR id <= ?", at, id)
	} else {
		directQ = directQ.Where("recorded_at < ? OR balance_after < balance_before OR id <= ?", at, id)
		batchQ = batchQ.Where("recorded_at < ? OR delta < 0", at)
	}
	if err := directQ.Select("COALESCE(SUM(balance_after - balance_before),0)").Scan(&direct).Error; err != nil {
		return 0, err
	}
	if err := batchQ.Select("COALESCE(SUM(delta),0)").Scan(&batch).Error; err != nil {
		return 0, err
	}
	return direct + batch, nil
}

func ReconcileBatchRefunds(ctx context.Context, db *gorm.DB, cutoff time.Time, limit int) (int, error) {
	var credits []WalletBatchMember
	db = db.WithContext(ctx)
	if err := db.Where("checked_at IS NULL AND delta > 0 AND recorded_at <= ?", cutoff.Unix()).Order("id").Limit(limit).Find(&credits).Error; err != nil {
		return 0, err
	}
	for i, credit := range credits {
		err := db.Transaction(func(tx *gorm.DB) error {
			now := time.Now().Unix()
			ref, linked := strings.CutPrefix(credit.Reference, "request/")
			linked = linked && ref != "" && !strings.Contains(ref, "/")
			remaining := credit.Delta
			if linked {
				var err error
				remaining, err = requestWalletNet(tx, credit.UserID, credit.Reference, credit.RecordedAt, credit.ID, true)
				if err != nil {
					return err
				}
			}
			update := tx.Model(&WalletBatchMember{}).Where("id = ? AND checked_at IS NULL", credit.ID).Updates(map[string]any{"checked_at": now, "difference": min(max(remaining, 0), credit.Delta)})
			if update.Error != nil || update.RowsAffected == 0 {
				return update.Error
			}
			if remaining <= 0 {
				return nil
			}
			if !linked {
				return tx.Create(&ReconciliationAlert{EventKey: "batch_member/" + strconv.FormatInt(credit.ID, 10), UserID: credit.UserID, Reason: "missing_batch_reference", Difference: credit.Delta, CreatedAt: now, ReviewStatus: "open", Delivery: "pending"}).Error
			}
			// One incident per user/request, even when several batch credits arrive together.
			return recordRefundException(tx, credit.UserID, credit.Reference, 0, now)
		})
		if err != nil {
			return i, err
		}
	}
	return len(credits), nil
}

func recordRefundException(tx *gorm.DB, userID int, reference string, movementID, now int64) error {
	var direct, batch int64
	prefix := reference + "/"
	if err := tx.Model(&WalletMovement{}).Select("COALESCE(SUM(difference),0)").Where("user_id = ? AND substr(source,1,?) = ? AND reason = ?", userID, len(prefix), prefix, "excess_refund").Scan(&direct).Error; err != nil {
		return err
	}
	if err := tx.Model(&WalletBatchMember{}).Select("COALESCE(SUM(difference),0)").Where("user_id = ? AND reference = ?", userID, reference).Scan(&batch).Error; err != nil {
		return err
	}
	alert := ReconciliationAlert{EventKey: "refund/" + strconv.Itoa(userID) + "/" + reference, MovementID: movementID, UserID: userID, Reason: "excess_refund", Difference: direct + batch, CreatedAt: now, ReviewStatus: "open", Delivery: "pending"}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_key"}}, DoUpdates: clause.AssignmentColumns([]string{"difference"})}).Create(&alert).Error
}

type WalletDayBucket struct {
	Status    string `json:"status"`
	Count     int64  `json:"count"`
	Excess    int64  `json:"excess"`
	Shortfall int64  `json:"shortfall"`
}

func WalletDayBuckets(db *gorm.DB, start, end int64) ([]WalletDayBucket, error) {
	var buckets []WalletDayBucket
	if err := db.Model(&WalletMovement{}).Select("COALESCE(check_status,'') AS status, COUNT(*) AS count, SUM(CASE WHEN difference > 0 THEN difference ELSE 0 END) AS excess, SUM(CASE WHEN difference < 0 THEN difference ELSE 0 END) AS shortfall").Where("recorded_at >= ? AND recorded_at < ?", start, end).Group("check_status").Scan(&buckets).Error; err != nil {
		return nil, err
	}
	var batch WalletDayBucket
	if err := db.Model(&WalletBatchMember{}).Select("COUNT(*) AS count, COALESCE(SUM(difference),0) AS excess").Where("recorded_at >= ? AND recorded_at < ? AND difference > 0", start, end).Scan(&batch).Error; err != nil {
		return nil, err
	}
	if batch.Count > 0 {
		batch.Status = "batch_excess_refund"
		buckets = append(buckets, batch)
	}
	return buckets, nil
}
