package model

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// A revision records the channel used to read a shared wallet. Other channels
// using the same wallet belong on the same account statement.
type ReconciliationSource struct {
	ID         int64  `gorm:"primaryKey" json:"id"`
	Account    string `gorm:"size:96;index" json:"account"`
	ChannelID  int    `json:"channel_id"`
	Mode       string `gorm:"size:24" json:"mode"`
	CreatedAt  int64  `json:"created_at"`
	OperatorID int    `json:"operator_id"`
}

type ReconciliationSnapshot struct {
	ID         int64   `gorm:"primaryKey" json:"id"`
	SourceID   int64   `gorm:"uniqueIndex:idx_recon_source_slot" json:"source_id"`
	Slot       int64   `gorm:"uniqueIndex:idx_recon_source_slot" json:"slot"`
	Account    string  `gorm:"size:96" json:"account"`
	ChannelID  int     `json:"channel_id"`
	Mode       string  `gorm:"size:24" json:"mode"`
	ObservedAt int64   `gorm:"index" json:"observed_at"`
	Amount     *string `gorm:"size:64" json:"amount"`
	Unit       string  `gorm:"size:24" json:"unit"`
	Status     string  `gorm:"size:32" json:"status"`
	Identity   string  `gorm:"size:64" json:"-"`
}

type ReconciliationDayEvidence struct {
	ChannelID   int                     `json:"channel_id"`
	LastReading *ReconciliationSnapshot `json:"last_reading,omitempty"`
	LastStatus  string                  `json:"last_status,omitempty"`
	Account     string                  `json:"account"`
	Mode        string                  `json:"mode"`
	Opening     *ReconciliationSnapshot `json:"opening"`
	Closing     *ReconciliationSnapshot `json:"closing"`
	Usage       *string                 `json:"usage"`
	Status      string                  `json:"status"`
}

// Midnight readings are taken during the first collection slot. Return their
// exact timestamps so the operator can distinguish the measured period.
func ReconciliationEvidenceForDay(db *gorm.DB, start time.Time) ([]ReconciliationDayEvidence, error) {
	end := start.AddDate(0, 0, 1)
	latest := db.Model(&ReconciliationSource{}).Select("MAX(id)").Where("created_at < ?", end.Unix()).Group("account")
	var sources []ReconciliationSource
	if err := db.Where("id IN (?)", latest).Order("account").Find(&sources).Error; err != nil {
		return nil, err
	}
	var snapshots []ReconciliationSnapshot
	if err := db.Where("observed_at >= ? AND observed_at < ?", start.Unix(), end.Add(15*time.Minute).Unix()).Order("observed_at, id").Find(&snapshots).Error; err != nil {
		return nil, err
	}
	bySource := make(map[int64][]ReconciliationSnapshot)
	for _, snap := range snapshots {
		bySource[snap.SourceID] = append(bySource[snap.SourceID], snap)
	}
	rows := make([]ReconciliationDayEvidence, 0, len(sources))
	for _, source := range sources {
		if source.Mode == "manual" {
			continue
		}
		row := ReconciliationDayEvidence{ChannelID: source.ChannelID, Account: source.Account, Mode: source.Mode, Status: "missing_boundary"}
		var previous *ReconciliationSnapshot
		var prior decimal.Decimal
		interruption := ""
		for i := range bySource[source.ID] {
			snap := &bySource[source.ID][i]
			if snap.Slot < start.Unix() || snap.Slot > end.Unix() {
				continue
			}
			row.LastStatus = snap.Status
			if previous != nil && (snap.Identity != "" || snap.Status == "observed") &&
				(snap.Identity == "" || snap.Identity != previous.Identity || (snap.Status == "observed" && (snap.Unit != previous.Unit || snap.Mode != previous.Mode))) {
				interruption = "source_changed"
			}
			if snap.Status != "observed" || snap.Amount == nil {
				continue
			}
			if source.Mode == "compatible" {
				row.Mode = snap.Mode
			}
			if snap.ObservedAt < end.Unix() {
				row.LastReading = snap
			}
			current, err := decimal.NewFromString(*snap.Amount)
			if err != nil {
				return nil, err
			}
			if previous != nil && interruption == "" && row.Mode == "newapi_key_usage" && current.LessThan(prior) {
				interruption = "counter_reset"
			}
			if row.Opening == nil && snap.Slot == start.Unix() && snap.ObservedAt < start.Add(15*time.Minute).Unix() {
				row.Opening = snap
			}
			if snap.Slot == end.Unix() && snap.ObservedAt >= end.Unix() {
				row.Closing = snap
				break
			}
			previous = snap
			prior = current
		}
		if interruption != "" {
			row.Status = interruption
		} else if row.Mode == "subscription_daily" {
			row.Status = "subscription_reported"
		} else if row.Opening != nil && row.Closing != nil {
			row.Status = "confirm_net_credits"
			if row.Mode == "newapi_key_usage" {
				open, _ := decimal.NewFromString(*row.Opening.Amount)
				close, _ := decimal.NewFromString(*row.Closing.Amount)
				usage := close.Sub(open).String()
				row.Status = "measured_usage"
				row.Usage = &usage
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}
