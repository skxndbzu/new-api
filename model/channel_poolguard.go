package model

import (
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var ErrChannelGuardConflict = errors.New("channel control version or isolation ownership changed")

// ChannelGuardReceipt survives retries and restarts. An operation ID can never
// be reused for a different channel or a later isolation cycle.
type ChannelGuardReceipt struct {
	OperationID string `gorm:"type:varchar(128);primaryKey"`
	ChannelID   int    `gorm:"index;not null"`
	Version     int64  `gorm:"not null"`
	Restored    bool
}

type ChannelGuardState struct {
	ChannelID      int    `json:"channelId"`
	OperationID    string `json:"operationId"`
	ControlVersion string `json:"controlVersion"`
	Enabled        bool   `json:"enabled"`
	State          string `json:"state"`
}

func ControlChannelGuard(id int, operation, action string, expected int64) (ChannelGuardState, error) {
	var result ChannelGuardState
	err := DB.Transaction(func(tx *gorm.DB) error {
		var channel Channel
		if err := lockForUpdate(tx).First(&channel, id).Error; err != nil {
			return err
		}
		var receipt ChannelGuardReceipt
		err := tx.First(&receipt, "operation_id = ?", operation).Error
		found := err == nil
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if found && receipt.ChannelID != id {
			return ErrChannelGuardConflict
		}
		state := "conflict"
		if found && receipt.Version == channel.ControlVersion {
			if receipt.Restored && channel.Status == common.ChannelStatusEnabled && channel.GuardOperation == "" {
				state = "restored"
			}
			if !receipt.Restored && channel.GuardOperation == operation && channel.Status == common.ChannelStatusManuallyDisabled {
				state = "isolated"
			}
		} else if !found && channel.Status == common.ChannelStatusEnabled && channel.GuardOperation == "" {
			state = "none"
		}
		if action == "disable" && state != "isolated" {
			if found || state != "none" || expected != channel.ControlVersion {
				return ErrChannelGuardConflict
			}
			channel.ControlVersion++
			channel.Status = common.ChannelStatusManuallyDisabled
			channel.GuardOperation = operation
			receipt = ChannelGuardReceipt{OperationID: operation, ChannelID: id, Version: channel.ControlVersion}
			if err := tx.Create(&receipt).Error; err != nil {
				return err
			}
			state = "isolated"
		} else if action == "restore" && state != "restored" {
			if state != "isolated" {
				return ErrChannelGuardConflict
			}
			channel.ControlVersion++
			channel.Status = common.ChannelStatusEnabled
			channel.GuardOperation = ""
			receipt.Version, receipt.Restored = channel.ControlVersion, true
			if err := tx.Save(&receipt).Error; err != nil {
				return err
			}
			state = "restored"
		}
		if action != "inspect" {
			if err := tx.Model(&Channel{}).Where("id = ?", id).Updates(map[string]any{
				"status": channel.Status, "control_version": channel.ControlVersion, "guard_operation": channel.GuardOperation,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&Ability{}).Where("channel_id = ?", id).Update("enabled", channel.Status == common.ChannelStatusEnabled).Error; err != nil {
				return err
			}
		}
		result = ChannelGuardState{id, operation, strconv.FormatInt(channel.ControlVersion, 10), channel.Status == common.ChannelStatusEnabled, state}
		return nil
	})
	if err == nil && action != "inspect" && common.MemoryCacheEnabled {
		InitChannelCache()
	}
	return result, err
}
