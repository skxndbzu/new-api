package model

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Use dedicated empty reconciliation databases. Never drop or reuse a real users table.
func TestWalletMovementCapture(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("RECON_TEST_" + map[string]string{"mysql": "MYSQL", "postgres": "POSTGRES"}[dialect] + "_DSN")
			if dialect == "sqlite" {
				old := common.SQLitePath
				common.SQLitePath = filepath.Join(t.TempDir(), "wallet.db")
				t.Cleanup(func() { common.SQLitePath = old })
				dsn = "local"
			}
			if dsn == "" {
				t.Skip("dedicated reconciliation test database unavailable")
			}
			t.Setenv("RECON_TEST_DSN", dsn)
			db, _, err := chooseDB("RECON_TEST_DSN", false)
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqlDB.Close() })
			require.False(t, db.Migrator().HasTable("users"))
			require.NoError(t, db.AutoMigrate(&User{}))
			u := User{Username: "reconciliation-test", Quota: 100}
			require.NoError(t, db.Create(&u).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&User{}, &WalletMovement{}))
				require.NoError(t, installWalletMovementCapture(db))
			}
			require.NoError(t, db.Model(&u).Update("quota", 180).Error)
			require.NoError(t, db.Model(&u).Update("quota", 100).Error)
			aborted := errors.New("cancel")
			err = db.Transaction(func(tx *gorm.DB) error {
				if err := tx.Model(&u).Update("quota", 250).Error; err != nil {
					return err
				}
				return aborted
			})
			require.ErrorIs(t, err, aborted)
			var rows []WalletMovement
			require.NoError(t, db.Order("id").Find(&rows).Error)
			require.Len(t, rows, 2)
			assert.EqualValues(t, 100, rows[0].BalanceBefore)
			assert.EqualValues(t, 180, rows[0].BalanceAfter)
			assert.EqualValues(t, 180, rows[1].BalanceBefore)
			assert.EqualValues(t, 100, rows[1].BalanceAfter)
			assert.Equal(t, u.Id, rows[0].UserID)
			assert.Positive(t, rows[0].RecordedAt)
			require.NoError(t, db.AutoMigrate(&TopUp{}, &ReconciliationAlert{}))
			credit := 80
			order := TopUp{UserId: u.Id, TradeNo: "RECON-TEST", Status: common.TopUpStatusSuccess, CreditedQuota: &credit}
			require.NoError(t, db.Create(&order).Error)
			ref := "topup/" + strconv.Itoa(order.Id)
			for range 2 {
				require.NoError(t, db.Model(&u).Updates(walletUpdate(gorm.Expr("quota + ?", credit), ref)).Error)
			}
			// An external update after a legitimate credit must not inherit its receipt.
			require.NoError(t, db.Model(&u).Update("quota", 300).Error)
			cutoff := time.Now().Add(time.Hour)
			n, err := ReconcileWalletMovements(t.Context(), db, cutoff, 100)
			require.NoError(t, err)
			require.Equal(t, 5, n)
			n, err = ReconcileWalletMovements(t.Context(), db, cutoff, 100)
			require.NoError(t, err)
			require.Zero(t, n)
			var alerts []ReconciliationAlert
			require.NoError(t, db.Order("id").Find(&alerts).Error)
			require.Len(t, alerts, 4)
			assert.Equal(t, "duplicate_credit", alerts[2].Reason)
			assert.EqualValues(t, 80, alerts[2].Difference)
			assert.Equal(t, "missing_source", alerts[3].Reason)
			assert.EqualValues(t, 40, alerts[3].Difference)

			require.NoError(t, db.AutoMigrate(&ReconciliationStatement{}))
			first := ReconciliationStatement{Day: "2026-12-09", Account: "shared", Channels: "38,91", Unit: "credits", Opening: "200", Closing: "180", NetCredit: "0", Evidence: "receipt-1"}
			require.NoError(t, first.SaveRevision(t.Context(), db, 7))
			assert.Equal(t, 1, first.Revision)
			stale := first
			second := first
			second.UnitCostCNY = "0.5"
			require.NoError(t, second.SaveRevision(t.Context(), db, 7))
			assert.Equal(t, 2, second.Revision)
			require.Error(t, stale.SaveRevision(t.Context(), db, 7))
			var history []ReconciliationStatement
			require.NoError(t, db.Order("revision").Find(&history).Error)
			require.Len(t, history, 2)
			assert.Empty(t, history[0].UnitCostCNY)
			assert.Equal(t, "0.5", history[1].UnitCostCNY)

			require.NoError(t, db.AutoMigrate(&WalletBatchMember{}))
			midnight := time.Date(2026, 12, 10, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
			reserve := WalletBatchMember{UserID: u.Id, Reference: "request/cross-day", Batch: "old", Delta: -100, RecordedAt: midnight.Add(-time.Minute).Unix()}
			release := WalletBatchMember{UserID: u.Id, Reference: reserve.Reference, Batch: "new", Delta: 100, RecordedAt: midnight.Add(time.Minute).Unix()}
			require.NoError(t, db.Create(&reserve).Error)
			require.NoError(t, db.Create(&release).Error)
			n, err = ReconcileBatchRefunds(t.Context(), db, midnight.Add(time.Hour), 100)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			var refundAlerts int64
			require.NoError(t, db.Model(&ReconciliationAlert{}).Where("reason = ?", "excess_refund").Count(&refundAlerts).Error)
			assert.Zero(t, refundAlerts)
			release.ID = 0
			release.Delta = 3
			require.NoError(t, db.Create(&release).Error)
			n, err = ReconcileBatchRefunds(t.Context(), db, midnight.Add(time.Hour), 100)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			var extra ReconciliationAlert
			require.NoError(t, db.Where("reason = ?", "excess_refund").First(&extra).Error)
			assert.EqualValues(t, 3, extra.Difference)

			unlinked := WalletBatchMember{UserID: u.Id, Reference: "unlinked", Batch: "offset", Delta: 9, RecordedAt: midnight.Unix()}
			debit := WalletBatchMember{UserID: u.Id, Reference: "request/ordinary", Batch: "offset", Delta: -9, RecordedAt: midnight.Unix()}
			require.NoError(t, db.Create(&[]WalletBatchMember{unlinked, debit}).Error)
			n, err = ReconcileBatchRefunds(t.Context(), db, midnight.Add(time.Hour), 100)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			n, err = ReconcileBatchRefunds(t.Context(), db, midnight.Add(time.Hour), 100)
			require.NoError(t, err)
			assert.Zero(t, n)
			var unlinkedAlert ReconciliationAlert
			require.NoError(t, db.Where("reason = ?", "missing_batch_reference").First(&unlinkedAlert).Error)
			assert.EqualValues(t, 9, unlinkedAlert.Difference)
			assert.Equal(t, "pending", unlinkedAlert.Delivery)

			batch := userWalletBatch{stamp: walletStamp("relay_batch"), userID: u.Id, quota: -10, usedQuota: 10, requestCount: 1,
				members: []WalletBatchMember{{UserID: u.Id, Reference: "request/retry", Delta: -10, RecordedAt: midnight.Unix()}},
			}
			require.Error(t, batch.apply(db))
			require.NoError(t, db.AutoMigrate(&WalletBatchReceipt{}))
			for range 2 {
				require.NoError(t, batch.apply(db))
			}
			var settled User
			require.NoError(t, db.First(&settled, u.Id).Error)
			assert.Equal(t, 290, settled.Quota)
			assert.Equal(t, 1, settled.RequestCount)
			assert.Equal(t, 10, settled.UsedQuota)
			var memberCount int64
			require.NoError(t, db.Model(&WalletBatchMember{}).Where("batch = ?", batch.stamp).Count(&memberCount).Error)
			assert.EqualValues(t, 1, memberCount)

			for _, tc := range []struct{ source, reason string }{
				{"unrecognized/fixture", "unknown_source"},
				{"request", "invalid_reference"},
			} {
				change := WalletMovement{UserID: u.Id, Source: tc.source, BalanceBefore: 290, BalanceAfter: 301, RecordedAt: midnight.Unix()}
				require.NoError(t, db.Create(&change).Error)
				_, err := ReconcileWalletMovements(t.Context(), db, time.Now().AddDate(1, 0, 0), 100)
				require.NoError(t, err)
				var alert ReconciliationAlert
				require.NoError(t, db.Where("movement_id = ?", change.ID).First(&alert).Error)
				assert.Equal(t, tc.reason, alert.Reason)
				assert.EqualValues(t, 11, alert.Difference)
				assert.Equal(t, "pending", alert.Delivery)
			}

			require.NoError(t, db.AutoMigrate(&ReconciliationSource{}, &ReconciliationSnapshot{}))
			for _, tc := range []struct{ account, mode, middle, middleIdentity, status string }{
				{"a", "newapi_key_usage", "110", "", "measured_usage"},
				{"b", "newapi_key_usage", "1", "", "counter_reset"},
				{"c", "newapi_wallet", "105", "", "confirm_net_credits"},
				{"d", "newapi_key_usage", "1", "replacement", "source_changed"},
				{"e", "newapi_key_usage", "", "replacement", "source_changed"},
			} {
				src := ReconciliationSource{Account: tc.account, Mode: tc.mode, CreatedAt: midnight.Unix() - 60}
				require.NoError(t, db.Create(&src).Error)
				for i, amount := range []string{"100", tc.middle, "120"} {
					slot := midnight.Add(time.Duration(i) * 12 * time.Hour).Unix()
					snap := ReconciliationSnapshot{Account: src.Account, SourceID: src.ID, Mode: src.Mode, Slot: slot, ObservedAt: slot + 35, Status: "observed", Amount: &amount, Identity: "fixture", Unit: "quota"}
					if i == 1 && tc.middleIdentity != "" {
						snap.Identity = tc.middleIdentity
						if amount == "" {
							snap.Status, snap.Amount = "http_403", nil
						}
					}
					require.NoError(t, db.Create(&snap).Error)
				}
				evidence, err := ReconciliationEvidenceForDay(db, midnight)
				require.NoError(t, err)
				row := evidence[len(evidence)-1]
				assert.Equal(t, tc.status, row.Status)
				if tc.status == "measured_usage" {
					require.NotNil(t, row.Usage)
					assert.Equal(t, "20", *row.Usage)
				} else {
					assert.Nil(t, row.Usage)
				}
			}

		})
	}
}

func TestReconciliationStatementAmounts(t *testing.T) {
	statement := ReconciliationStatement{Opening: "200", Closing: "180", NetCredit: "0", UnitCostCNY: "0.50", BusinessIncomeCNY: "15", PrivateCostCNY: "0", TestCostCNY: "0", UnassignedCostCNY: "0"}
	amounts, err := statement.Amounts()
	require.NoError(t, err)
	assert.Equal(t, ReconciliationAmounts{Usage: "20", Cost: "10", BusinessCost: "10", Profit: "5", Margin: "33.33"}, amounts)
	statement.TestCostCNY = ""
	amounts, err = statement.Amounts()
	require.NoError(t, err)
	assert.Equal(t, "10", amounts.Cost)
	assert.Empty(t, amounts.Profit)
	statement.UnitCostCNY = ""
	amounts, err = statement.Amounts()
	require.NoError(t, err)
	assert.Empty(t, amounts.Cost)
	statement.UnitCostCNY = "0.50"
	statement.TestCostCNY = "11"
	_, err = statement.Amounts()
	require.Error(t, err)
}

func TestReconciliationChannelDay(t *testing.T) {
	truncateTables(t)
	for _, row := range []Log{
		{Type: LogTypeConsume, ChannelId: 2, TokenName: "Model test", TokenId: 9, Quota: 120, CreatedAt: 100},
		{Type: LogTypeConsume, ChannelId: 2, TokenName: "Model test", Content: "Model test", Quota: 20, CreatedAt: 101},
		{Type: LogTypeError, ChannelId: 2, CreatedAt: 102},
		{Type: LogTypeConsume, ChannelId: 2, Quota: 90, CreatedAt: 200},
	} {
		require.NoError(t, LOG_DB.Create(&row).Error)
	}
	rows, err := ReconciliationChannelUsage(t.Context(), LOG_DB, 100, 200)
	require.NoError(t, err)
	assert.Equal(t, []ReconciliationChannelDay{{Channel: 2, Requests: 1, ChargeQuota: 120, TestRequests: 1, TestQuota: 20, Errors: 1}}, rows)
}
