package requestmoderation

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Action is a durable, independently tracked side effect. A task can produce
// each action only once, including after re-review or a process restart.
type Action struct {
	ID        int64  `json:"id" gorm:"primaryKey"`
	TaskID    int64  `json:"task_id" gorm:"uniqueIndex:moderation_task_action"`
	Kind      string `json:"kind" gorm:"size:32;uniqueIndex:moderation_task_action"`
	PolicyID  int64  `json:"policy_id" gorm:"index:moderation_action_user"`
	UserID    int    `json:"user_id" gorm:"index:moderation_action_user"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	Status    string `json:"status" gorm:"size:24;index"`
	Error     string `json:"error" gorm:"size:64"`
}

func (Action) TableName() string { return "request_moderation_actions" }

type ActionHandler func(context.Context, Action) (string, error)

func qualifiesForAccountAction(t Task, p Policy) bool {
	if t.IsTest || !t.Complete || t.UserID <= 0 || t.Status != "completed" {
		return false
	}
	if t.HumanVerdict != "" {
		return t.HumanVerdict == "violation"
	}
	return !p.ActionsRequireHuman && t.Verdict == "violation" && severity(t.Severity) >= severity(p.MinSeverity)
}

func accountViolationCount(tx *gorm.DB, t Task, p Policy) (int, error) {
	var candidates []Task
	if err := tx.Where("user_id = ? AND policy_id = ? AND created_at > ? AND complete = ? AND is_test = ? AND status = ?", t.UserID, p.ID, unixNow()-int64(p.WindowHours)*3600, true, false, "completed").
		Where("human_verdict = ? OR (human_verdict = ? AND verdict = ?)", "violation", "", "violation").
		Order("id DESC").Limit(10000).Find(&candidates).Error; err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	for _, candidate := range candidates {
		if qualifiesForAccountAction(candidate, p) {
			seen[candidate.RequestID] = true
		}
	}
	return len(seen), nil
}

// Called inside the scheduler transaction, together with the verdict commit.
func queueAccountActions(tx *gorm.DB, t Task, p Policy) error {
	if (!p.EmailWarning && !p.DisableAccount) || !qualifiesForAccountAction(t, p) {
		return nil
	}
	var row PolicyRow
	if err := tx.First(&row, p.ID).Error; err != nil {
		return err
	}
	var current Policy
	if err := common.UnmarshalJsonStr(row.Payload, &current); err != nil {
		return err
	}
	if !current.Enabled || current.Version != p.Version {
		return nil
	}
	for _, kind := range []string{"warning_email", "disable_account"} {
		if (kind == "warning_email" && !current.EmailWarning) || (kind == "disable_account" && !current.DisableAccount) {
			continue
		}
		if kind == "disable_account" {
			count, err := accountViolationCount(tx, t, current)
			if err != nil {
				return err
			}
			if count < current.ViolationCount {
				continue
			}
		}
		// Bound repeated warnings and account actions to one per user/policy/day.
		// Failed or uncertain deliveries also count: SMTP cannot promise exactly once.
		var recent int64
		if err := tx.Model(&Action{}).Where("user_id = ? AND policy_id = ? AND kind = ? AND created_at > ? AND status <> ?", t.UserID, p.ID, kind, unixNow()-86400, "skipped").Count(&recent).Error; err != nil {
			return err
		}
		if recent > 0 {
			continue
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Action{TaskID: t.ID, PolicyID: p.ID, UserID: t.UserID, Kind: kind, CreatedAt: unixNow(), UpdatedAt: unixNow(), Status: "pending"}).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ClaimAction(ctx context.Context) (*Action, error) {
	var action Action
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var lock ConfigRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&lock, 1).Error; err != nil {
			return err
		}
		// Never replay an action whose external result is unknown after a crash.
		if err := tx.Model(&Action{}).Where("status = ? AND updated_at < ?", "running", unixNow()-300).
			Updates(map[string]any{"status": "action_unknown", "error": "action_result_unknown", "updated_at": unixNow()}).Error; err != nil {
			return err
		}
		if err := tx.Where("status = ?", "pending").Order("id").First(&action).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var task Task
		if err := tx.First(&task, action.TaskID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				action.Status, action.Error = "skipped", "action_no_longer_applicable"
				return tx.Model(&action).Updates(map[string]any{"status": action.Status, "error": action.Error, "updated_at": unixNow()}).Error
			}
			return err
		}
		var row PolicyRow
		if err := tx.First(&row, action.PolicyID).Error; err != nil {
			return err
		}
		var p Policy
		var config Config
		if err := common.UnmarshalJsonStr(row.Payload, &p); err != nil {
			return err
		}
		if err := common.UnmarshalJsonStr(lock.Payload, &config); err != nil {
			return err
		}
		allowed := config.Enabled && p.Enabled && p.Version == task.Version && qualifiesForAccountAction(task, p)
		if action.Kind == "warning_email" {
			allowed = allowed && p.EmailWarning
		} else if action.Kind == "disable_account" {
			count, err := accountViolationCount(tx, task, p)
			if err != nil {
				return err
			}
			allowed = allowed && p.DisableAccount && count >= p.ViolationCount
		} else {
			allowed = false
		}
		action.Status = "running"
		if !allowed {
			action.Status, action.Error = "skipped", "action_no_longer_applicable"
		}
		action.UpdatedAt = unixNow()
		return tx.Model(&action).Updates(map[string]any{"status": action.Status, "error": action.Error, "updated_at": action.UpdatedAt}).Error
	})
	if err == nil && action.ID == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return &action, err
}

func (e *Engine) dispatchActions() {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
		}
		if e.HandleAction == nil {
			continue
		}
		ctx, cancel := context.WithTimeout(e.ctx, 5*time.Second)
		action, err := e.Store.ClaimAction(ctx)
		cancel()
		if err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				e.Count("action_database_error", 1)
			}
			continue
		}
		if action.Status == "running" {
			e.executeAction(*action)
		}
	}
}

func (e *Engine) executeAction(action Action) {
	status, code := "failed", "action_execution_failed"
	defer func() {
		if recover() != nil {
			status, code = "action_unknown", "action_result_unknown"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := e.Store.DB.WithContext(ctx).Model(&Action{}).Where("id = ? AND status = ?", action.ID, "running").
			Updates(map[string]any{"status": status, "error": code, "updated_at": unixNow()}).Error; err != nil {
			e.Count("action_database_error", 1)
		}
	}()
	ctx, cancel := context.WithTimeout(e.ctx, 60*time.Second)
	defer cancel()
	result, err := e.HandleAction(ctx, action)
	if err != nil {
		common.SysError(common.LogText("request moderation action failed: action=%d kind=%s", action.ID, action.Kind))
		// Only the bounded host outcome code is exposed, never SMTP/SQL errors.
		switch result {
		case "mail_delivery_failed", "account_disable_failed":
			code = result
		}
		return
	}
	status, code = "succeeded", ""
	if result != "" {
		status = "skipped"
		switch result {
		case "user_email_missing", "protected_account", "account_already_disabled", "user_not_found":
			code = result
		default:
			code = "action_no_longer_applicable"
		}
	}
}
