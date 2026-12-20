package model

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"strings"
	"time"

	"gorm.io/gorm"
)

// WalletMovement records committed database balance changes, including writes
// from older binaries and SQL clients. Amounts use the native wallet unit.
type WalletMovement struct {
	ID            int64  `gorm:"primaryKey" json:"id"`
	UserID        int    `gorm:"index:idx_wallet_user_time,priority:1" json:"user_id"`
	RecordedAt    int64  `gorm:"index:idx_wallet_user_time,priority:2;index" json:"recorded_at"`
	Source        string `gorm:"size:192;index" json:"source"`
	BalanceBefore int64  `json:"balance_before"`
	BalanceAfter  int64  `json:"balance_after"`
	CheckedAt     *int64 `gorm:"index" json:"checked_at"`
	CheckStatus   string `gorm:"size:24;index" json:"check_status"`
	Reason        string `gorm:"size:64" json:"reason"`
	Difference    int64  `json:"difference"`
}

// A fresh stamp binds the business reference to this write. An uninstrumented
// update retains the old stamp and the trigger records an empty source.
func walletStamp(source string) string { return source + "/" + common.NewRequestId() }

func walletSource(fallback string, reference []string) string {
	if len(reference) == 1 && reference[0] != "" && len(reference[0]) <= 96 && !strings.Contains(reference[0], "/") {
		return "request/" + reference[0]
	}
	return fallback
}

type WalletBatchMember struct {
	ID         int64  `gorm:"primaryKey"`
	UserID     int    `gorm:"index:idx_wallet_batch_request,priority:1"`
	Reference  string `gorm:"size:128;index:idx_wallet_batch_request,priority:2"`
	Batch      string `gorm:"size:128;index"`
	Delta      int64
	Difference int64
	RecordedAt int64
	CheckedAt  *int64 `gorm:"index"`
}

func walletUpdate(value any, source string) map[string]any {
	return map[string]any{"quota": value, "wallet_stamp": walletStamp(source)}
}

// WalletMovementsForDay uses a half-open Beijing calendar day. A cursor stays
// stable while new rows arrive, including across midnight.
func WalletMovementsForDay(db *gorm.DB, day string, userID int, beforeID int64, limit int) ([]WalletMovement, error) {
	start, err := time.ParseInLocation(time.DateOnly, day, time.FixedZone("Asia/Shanghai", 8*3600))
	if err != nil {
		return nil, err
	}
	if userID < 0 || beforeID < 0 || limit < 1 || limit > 201 {
		return nil, fmt.Errorf("invalid wallet history filter")
	}
	q := db.Where("recorded_at >= ? AND recorded_at < ?", start.Unix(), start.AddDate(0, 0, 1).Unix())
	if userID != 0 {
		q = q.Where("user_id = ?", userID)
	}
	if beforeID != 0 {
		q = q.Where("id < ?", beforeID)
	}
	rows := make([]WalletMovement, 0)
	err = q.Order("id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

// Install after user-table migrations: SQLite table rebuilds remove triggers.
func installWalletMovementCapture(db *gorm.DB) error {
	const insert = "INSERT INTO wallet_movements(user_id, source, recorded_at, balance_before, balance_after) VALUES (NEW.id, CASE WHEN COALESCE(NEW.wallet_stamp,'') <> COALESCE(OLD.wallet_stamp,'') THEN NEW.wallet_stamp ELSE '' END, "
	switch db.Dialector.Name() {
	case "sqlite":
		return db.Exec("CREATE TRIGGER IF NOT EXISTS newapi_wallet_movement AFTER UPDATE OF quota ON users WHEN NEW.quota <> OLD.quota BEGIN " + insert + "CAST(strftime('%s','now') AS INTEGER), OLD.quota, NEW.quota); END").Error
	case "mysql":
		var count int64
		if err := db.Raw("SELECT COUNT(*) FROM information_schema.triggers WHERE trigger_schema = DATABASE() AND event_object_table = 'users' AND trigger_name = 'newapi_wallet_movement'").Scan(&count).Error; err != nil || count > 0 {
			return err
		}
		pool, err := db.DB()
		if err != nil {
			return err
		}
		_, err = pool.ExecContext(db.Statement.Context, "CREATE TRIGGER newapi_wallet_movement AFTER UPDATE ON users FOR EACH ROW BEGIN IF NEW.quota <> OLD.quota THEN "+insert+"UNIX_TIMESTAMP(), OLD.quota, NEW.quota); END IF; END")
		return err
	case "postgres":
		return db.Transaction(func(tx *gorm.DB) error {
			var count int64
			if err := tx.Raw("SELECT COUNT(*) FROM pg_trigger WHERE tgrelid='users'::regclass AND tgname='newapi_wallet_movement' AND NOT tgisinternal").Scan(&count).Error; err != nil || count > 0 {
				return err
			}
			if err := tx.Exec("CREATE OR REPLACE FUNCTION newapi_record_wallet_movement() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN " + insert + "floor(extract(epoch FROM clock_timestamp()))::bigint, OLD.quota, NEW.quota); RETURN NEW; END $$").Error; err != nil {
				return err
			}
			return tx.Exec("CREATE TRIGGER newapi_wallet_movement AFTER UPDATE OF quota ON users FOR EACH ROW WHEN (OLD.quota IS DISTINCT FROM NEW.quota) EXECUTE PROCEDURE newapi_record_wallet_movement()").Error
		})
	default:
		return fmt.Errorf("unsupported wallet database dialect %q", db.Dialector.Name())
	}
}
