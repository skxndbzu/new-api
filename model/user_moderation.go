package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// DisableUserForModeration changes only account status. Never allow an
// automated policy to disable an administrator or overwrite profile fields.
func DisableUserForModeration(ctx context.Context, userID int) (string, error) {
	if userID <= 0 {
		return "user_not_found", nil
	}
	outcome := ""
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current User
		if err := lockForUpdate(tx).First(&current, userID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				outcome = "user_not_found"
				return nil
			}
			return err
		}
		if current.Role >= common.RoleAdminUser {
			outcome = "protected_account"
			return nil
		}
		if current.Status == common.UserStatusDisabled {
			outcome = "account_already_disabled"
			return nil
		}
		patch := User{Id: userID, Status: common.UserStatusDisabled}
		return patch.UpdateWithTx(tx, false)
	})
	if err != nil || outcome == "protected_account" || outcome == "user_not_found" {
		return outcome, err
	}
	// Refresh the distributed auth fence/cache and revoke browser sessions even
	// on an idempotent retry. API-token auth also observes the disabled status.
	cacheErr := PublishUserAuthCache(userID)
	_, sessionErr := RevokeAllUserSessions(userID, "moderation_account_disabled")
	return outcome, errors.Join(cacheErr, sessionErr)
}
