package controller

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReconciliationDailyCoverageAndStatementHistory(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReconciliationStatement{}, &model.ReconciliationSource{}, &model.ReconciliationSnapshot{}, &model.WalletMovement{}, &model.WalletBatchMember{}, &model.Log{}))
	day := "2026-12-09"
	first := time.Date(2026, 12, 9, 0, 44, 0, 0, time.FixedZone("CST", 8*3600)).Unix()
	checked := first + 300
	channel := model.Channel{Name: "test upstream", Type: constant.ChannelTypeSub2API, Balance: 0, BalanceUpdatedTime: checked}
	require.NoError(t, db.AutoMigrate(&model.Channel{}))
	require.NoError(t, db.Create(&channel).Error)
	idle := model.Channel{Name: "idle upstream", CreatedTime: first}
	require.NoError(t, db.Create(&idle).Error)
	future := model.Channel{Name: "future upstream", CreatedTime: first + 86400}
	require.NoError(t, db.Create(&future).Error)
	require.NoError(t, model.LOG_DB.Create(&model.Log{ChannelId: channel.Id, Type: model.LogTypeConsume, CreatedAt: first, Quota: 500000}).Error)
	require.NoError(t, db.Create(&model.WalletMovement{RecordedAt: first, CheckedAt: &checked, CheckStatus: "matched"}).Error)
	complete := model.ReconciliationStatement{
		Day: day, Account: "shared wallet", Revision: 1, Opening: "200", Closing: "180",
		NetCredit: "0", UnitCostCNY: "0.50", BusinessIncomeCNY: "15", PrivateCostCNY: "0",
		TestCostCNY: "0", UnassignedCostCNY: "0", Evidence: "original",
	}
	require.NoError(t, db.Create(&complete).Error)
	complete.ID = 0
	complete.Revision = 2
	complete.Evidence = "updated"
	require.NoError(t, db.Create(&complete).Error)
	require.NoError(t, db.Create(&model.ReconciliationStatement{Day: day, Account: "incomplete", Revision: 1,
		Opening: "200", Closing: "180", NetCredit: "0", BusinessIncomeCNY: "50"}).Error)

	daily := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(daily)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/reconciliation/daily?day="+day, nil)
	ReconciliationDaily(c)
	var report struct {
		Success bool
		Data    struct {
			Channels     []model.ReconciliationChannelDay
			ChannelNames map[int]string `json:"channel_names"`
			Totals       struct {
				Covered int    `json:"covered_accounts"`
				Income  string `json:"income_cny"`
				Profit  string `json:"profit_cny"`
			}
			Coverage struct {
				First   int64 `json:"first_recorded_at"`
				Checked int64 `json:"last_checked_at"`
			} `json:"wallet_coverage"`
		}
	}
	require.NoError(t, common.Unmarshal(bytes.TrimSpace(daily.Body.Bytes()), &report))
	require.True(t, report.Success, daily.Body.String())
	assert.Equal(t, first, report.Data.Coverage.First)
	assert.Equal(t, checked, report.Data.Coverage.Checked)
	assert.Equal(t, 1, report.Data.Totals.Covered)
	assert.Equal(t, "15", report.Data.Totals.Income)
	assert.Equal(t, "5", report.Data.Totals.Profit)
	assert.Equal(t, "test upstream", report.Data.ChannelNames[channel.Id])

	assert.Equal(t, "idle upstream", report.Data.ChannelNames[idle.Id])
	assert.NotContains(t, report.Data.ChannelNames, future.Id)
	require.Len(t, report.Data.Channels, 2)
	assert.Equal(t, model.ReconciliationChannelDay{Channel: idle.Id}, report.Data.Channels[1])

	balances := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(balances)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/reconciliation/channel-balances", nil)
	ReconciliationChannelBalances(c)
	require.Equal(t, http.StatusOK, balances.Code)
	assert.Contains(t, balances.Body.String(), `"name":"test upstream"`)
	assert.Contains(t, balances.Body.String(), `"balance":0`)
	assert.Contains(t, balances.Body.String(), `"unit":"USD"`)
	assert.NotContains(t, balances.Body.String(), `"key":`)

	history := httptest.NewRecorder()
	c, _ = gin.CreateTestContext(history)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/reconciliation/statements?day="+day+"&account=shared+wallet&before_revision=2", nil)
	ReconciliationStatementHistory(c)
	var revisions struct {
		Success bool
		Data    struct {
			Rows []model.ReconciliationStatement
		}
	}
	require.NoError(t, common.Unmarshal(history.Body.Bytes(), &revisions))
	require.True(t, revisions.Success)
	require.Len(t, revisions.Data.Rows, 1)
	assert.Equal(t, "original", revisions.Data.Rows[0].Evidence)
}

func TestReconciliationReview(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReconciliationAlert{}))
	alert := model.ReconciliationAlert{EventKey: "review/fixture", ReviewStatus: "open", Delivery: "retry", Attempts: 2}
	require.NoError(t, db.Create(&alert).Error)
	for _, test := range []struct {
		body   string
		status int
	}{
		{`{"status":"resolved","note":" "}`, 400},
		{`{"status":"resolved","note":"Matched supplier receipt"}`, 200},
		{`{"status":"dismissed","note":"Second review"}`, 409},
	} {
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Request = httptest.NewRequest("POST", "/review", strings.NewReader(test.body))
		c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(alert.ID, 10)}}
		c.Set("id", 41)
		ReconciliationReviewAlert(c)
		assert.Equal(t, test.status, response.Code)
	}
	require.NoError(t, db.First(&alert, alert.ID).Error)
	assert.Equal(t, "resolved", alert.ReviewStatus)
	assert.Equal(t, "Matched supplier receipt", alert.ReviewNote)
	assert.Equal(t, 41, alert.ReviewedBy)
	assert.Positive(t, alert.ReviewedAt)
	assert.Equal(t, "retry", alert.Delivery)
	assert.Equal(t, 2, alert.Attempts)
}

func TestReconciliationAutomaticCollection(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.ReconciliationSource{}, &model.ReconciliationSnapshot{}))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/usage" {
			_, _ = io.WriteString(w, `{"balance":12}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":true,"data":{"total_used":50}}`)
	}))
	defer server.Close()
	for _, kind := range []int{constant.ChannelTypeNewAPI, constant.ChannelTypeSub2API, constant.ChannelTypeOpenAI} {
		require.NoError(t, db.Create(&model.Channel{Type: kind, BaseURL: &server.URL, Key: "fixture"}).Error)
	}
	now := time.Now()
	n, err := collectReconciliationSnapshots(t.Context(), now)
	require.NoError(t, err)
	require.Equal(t, 3, n)
	n, err = collectReconciliationSnapshots(t.Context(), now)
	require.NoError(t, err)
	require.Zero(t, n)
	var rows []model.ReconciliationSnapshot
	require.NoError(t, db.Order("channel_id").Find(&rows).Error)
	require.Len(t, rows, 3)
	require.NotNil(t, rows[0].Amount)
	require.NotNil(t, rows[1].Amount)
	assert.Equal(t, "50", *rows[0].Amount)
	assert.Equal(t, "12", *rows[1].Amount)
	assert.Equal(t, "newapi_key_usage", rows[2].Mode)
	require.NotNil(t, rows[2].Amount)
	assert.Equal(t, "50", *rows[2].Amount)
}

func TestReconciliationSnapshotSources(t *testing.T) {
	for _, tc := range []struct{ mode, body, status, amount string }{
		{"newapi_wallet", `{"code":true,"data":{"total_available":8,"user_quota":{"total_available":920}}}`, "observed", "920"},
		{"newapi_wallet", `{"code":true,"data":{"total_available":8,"unlimited_quota":true}}`, "missing_field", ""},
		{"newapi_key_usage", `{"code":true,"data":{"total_used":0,"unlimited_quota":true}}`, "observed", "0"},
		{"sub2api_meter", `{"subscription":{"daily_usage_usd":7.50},"remaining":100}`, "subscription_daily", "7.5"},
		{"sub2api_wallet", `{"balance":21.25,"remaining":8}`, "observed", "21.25"},
		{"sub2api_wallet", `{"subscription":{},"remaining":-1}`, "subscription", ""},
	} {
		t.Run(tc.mode+"_"+tc.status, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			channel := model.Channel{BaseURL: &server.URL, Key: "fixture"}
			amount, status := observeReconciliationSource(t.Context(), &channel, tc.mode)
			assert.Equal(t, tc.status, status)
			if tc.amount == "" {
				assert.Nil(t, amount)
				return
			}
			require.NotNil(t, amount)
			assert.Equal(t, tc.amount, *amount)
		})
	}
}

func TestReconciliationEmailAndDigest(t *testing.T) {
	db := setupManageUserTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}, &model.ReconciliationAlert{}, &model.WalletMovement{}, &model.WalletBatchMember{}, &model.ReconciliationStatement{}, &model.ReconciliationSource{}, &model.ReconciliationSnapshot{}))
	root := model.User{Username: "recon-root", Email: "owner@example.test", Status: common.UserStatusEnabled, Role: common.RoleRootUser}
	require.NoError(t, db.Create(&root).Error)
	mailbox := newSecurityMailbox(t)
	const recipient = "finance@example.test"
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("PUT", "/api/reconciliation/settings", strings.NewReader(`{"recipient":"finance@example.test"}`))
	ReconciliationSaveSettings(c)
	require.Equal(t, 200, recorder.Code)
	require.Contains(t, recorder.Body.String(), recipient)
	now := time.Date(2026, 12, 10, 8, 0, 0, 0, time.FixedZone("CST", 8*3600))
	require.NoError(t, db.Create(&model.WalletBatchMember{UserID: 42, Reference: "request/over-refund", Delta: 7, RecordedAt: now.Add(-24 * time.Hour).Unix()}).Error)
	_, err := model.ReconcileBatchRefunds(t.Context(), db, now, 10)
	require.NoError(t, err)
	body, err := reconciliationDigestBody(t.Context(), "2026-12-09")
	require.NoError(t, err)
	assert.Contains(t, body, "未解释入账 +7")
	assert.Contains(t, body, "该日没有自动采集账户")
	require.NoError(t, db.Create(&model.ReconciliationSource{
		Account: "test wallet", Mode: "sub2api_wallet", CreatedAt: now.Add(-24 * time.Hour).Unix(),
	}).Error)
	require.NoError(t, db.Where("reason = ?", "excess_refund").Delete(&model.ReconciliationAlert{}).Error)
	require.NoError(t, queueReconciliationDigest(t.Context(), now.Add(-time.Second)))
	var count int64
	require.NoError(t, db.Model(&model.ReconciliationAlert{}).Count(&count).Error)
	require.Zero(t, count)
	for range 2 {
		require.NoError(t, queueReconciliationDigest(t.Context(), now))
	}
	alert := model.ReconciliationAlert{UserID: 42, EventKey: "movement/1", MovementID: 1, Reason: "missing_source", Delivery: "pending", Difference: 80}
	require.NoError(t, db.Create(&alert).Error)
	mailboxPort := common.SMTPPort
	common.SMTPPort = 0
	require.Error(t, deliverReconciliationAlerts(t.Context()))
	common.SMTPPort = mailboxPort
	var retry model.ReconciliationAlert
	require.NoError(t, db.Where("event_key = ?", alert.EventKey).First(&retry).Error)
	assert.Equal(t, "retry", retry.Delivery)
	assert.Greater(t, retry.NextAttempt, time.Now().Unix())
	require.NoError(t, db.Model(&retry).Update("next_attempt", 0).Error)
	for range 2 {
		require.NoError(t, deliverReconciliationAlerts(t.Context()))
	}
	mailbox.mutex.Lock()
	messages := append([]string(nil), mailbox.mail[recipient]...)
	assert.Empty(t, mailbox.mail[root.Email])
	mailbox.mutex.Unlock()
	require.Len(t, messages, 2)
	assert.Contains(t, messages[0], "+80")
	assert.Contains(t, messages[1], "2026-12-09")
	assert.Contains(t, messages[1], "待核")
	assert.Contains(t, messages[1], "边界读数缺失或不连续 1 个")
	require.NoError(t, db.Model(&model.ReconciliationAlert{}).Where("delivery = ? AND recipient = ?", "sent", recipient).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}
