package controller

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	moderation "github.com/QuantumNous/new-api/pkg/requestmoderation"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestUpstreamModerationBlockSignals(t *testing.T) {
	for _, tc := range []struct {
		message, code string
		status        int
		blocked       bool
	}{
		{"This session is blocked by cyber-security policy, please start a new session", "", 403, true},
		{"该会话已被网络安全策略屏蔽，请开启新会话", "", 403, true},
		{"provider rejected input", "prompt_blocked", 400, true},
		{"invalid API key", "", 403, false},
		{"quota exhausted", "", 429, false},
		{"Account eligibility changed; please retry with complete context", "", 503, false},
	} {
		t.Run(tc.message, func(t *testing.T) {
			err := types.NewErrorWithStatusCode(errors.New(tc.message), types.ErrorCode(tc.code), tc.status)
			assert.Equal(t, tc.blocked, upstreamModerationBlocked(err))
		})
	}
	assert.False(t, upstreamModerationBlocked(nil))
}

func TestModerationWarningEmailsDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var dialector gorm.Dialector
			switch dialect {
			case "sqlite":
				dialector = sqlite.Open(filepath.Join(t.TempDir(), "emails.db"))
			case "mysql":
				dsn := os.Getenv("REQUEST_MODERATION_TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("set REQUEST_MODERATION_TEST_MYSQL_DSN to an empty isolated database")
				}
				dialector = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("REQUEST_MODERATION_TEST_DSN")
				if dsn == "" {
					t.Skip("set REQUEST_MODERATION_TEST_DSN to an empty isolated database")
				}
				dialector = postgres.Open(dsn)
			}
			db, err := gorm.Open(dialector, &gorm.Config{})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
			require.False(t, db.Migrator().HasTable(&moderation.Action{}), "use an empty isolated database")
			require.False(t, db.Migrator().HasTable("users"), "use an empty isolated database")
			// Only the account identity columns used by this read-only endpoint.
			type userIdentity struct {
				ID        int `gorm:"primaryKey"`
				Username  string
				DeletedAt gorm.DeletedAt
			}
			require.NoError(t, db.Table("users").AutoMigrate(&userIdentity{}))
			require.NoError(t, db.AutoMigrate(&moderation.Action{}))
			t.Cleanup(func() {
				require.NoError(t, db.Migrator().DropTable(&moderation.Action{}, "users"))
			})
			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("Database: %s %s", dialect, version)
			require.NoError(t, db.Table("users").Create(&userIdentity{ID: 42, Username: "alice"}).Error)
			actions := []moderation.Action{
				{TaskID: 1, UserID: 42, Kind: "warning_email", Status: "succeeded", CreatedAt: 10, UpdatedAt: 20},
				{TaskID: 2, UserID: 43, Kind: "warning_email", Status: "succeeded", CreatedAt: 11, UpdatedAt: 30},
				{TaskID: 3, UserID: 42, Kind: "warning_email", Status: "failed", Error: "mail_delivery_failed", UpdatedAt: 40},
				{TaskID: 4, UserID: 42, Kind: "disable_account", Status: "succeeded", UpdatedAt: 50},
				{TaskID: 5, UserID: 42, Kind: "warning_email", Status: "pending", UpdatedAt: 40},
			}
			require.NoError(t, db.Create(&actions).Error)
			previousDB, previousEngine := model.DB, moderation.Active()
			model.DB = db
			moderation.SetActive(moderation.NewEngine(&moderation.Store{DB: db}, nil, nil))
			t.Cleanup(func() { model.DB = previousDB; moderation.SetActive(previousEngine) })
			for _, tc := range []struct {
				query string
				total int64
				tasks []int64
			}{
				{"", 2, []int64{2, 1}},
				{"?status=&user_id=42", 3, []int64{5, 3, 1}},
				{"?status=failed", 1, []int64{3}},
				{"?status=&start=11&end=20", 1, []int64{2}},
				{"?size=1&page=2", 2, []int64{1}},
				{"?user_id=999", 0, []int64{}},
				{"?status=succeeded%27%20OR%201=1--", 0, []int64{}},
			} {
				t.Run(tc.query, func(t *testing.T) {
					response := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(response)
					c.Request = httptest.NewRequest(http.MethodGet, "/warning_emails"+tc.query, nil)
					ModerationWarningEmails(c)
					require.Equal(t, http.StatusOK, response.Code)
					result := gjson.ParseBytes(response.Body.Bytes())
					assert.True(t, result.Get("success").Bool())
					assert.Equal(t, tc.total, result.Get("data.total").Int())
					got := []int64{}
					for _, item := range result.Get("data.items").Array() {
						got = append(got, item.Get("task_id").Int())
						assert.Equal(t, "warning_email", item.Get("kind").String())
						if item.Get("user_id").Int() == 42 {
							assert.Equal(t, "alice", result.Get("data.usernames.42").String())
						}
					}
					assert.Equal(t, tc.tasks, got)
					assert.True(t, result.Get("data.items").IsArray())
				})
			}
			t.Run("dashboard", func(t *testing.T) {
				t.Cleanup(func() {
					require.NoError(t, db.Migrator().DropTable(&moderation.Task{}, &moderation.History{}, &moderation.ConfigRow{}, &moderation.PolicyRow{}, &moderation.Restriction{}, &moderation.Counter{}, &moderation.Budget{}, "logs", "channels"))
				})
				require.NoError(t, db.AutoMigrate(&moderation.Task{}, &moderation.ConfigRow{}, &moderation.PolicyRow{}, &moderation.Restriction{}, &moderation.Counter{}, &moderation.Budget{}))
				type historyFields struct {
					TaskID       int64
					Kind         string
					CreatedAt    int64
					InputTokens  int64
					OutputTokens int64
				}
				history := db.Table((moderation.History{}).TableName())
				require.NoError(t, history.AutoMigrate(&historyFields{}))
				ctx := context.Background()
				now := time.Date(2026, time.November, 23, 18, 0, 0, 0, time.UTC)
				// 00:00 on November 24 in Beijing, before UTC rolls over.
				midnight := time.Date(2026, time.November, 23, 16, 0, 0, 0, time.UTC)
				config := moderation.DefaultConfig()
				config.Enabled = true
				payload, err := common.Marshal(config)
				require.NoError(t, err)
				require.NoError(t, db.Create(&moderation.ConfigRow{ID: 1, Payload: string(payload)}).Error)
				policy := moderation.DefaultPolicy()
				policy.ID, policy.Enabled, policy.Name, policy.Channels, policy.Models = 1, true, "Policy", []int{4}, []string{"covered"}
				policy.Rules = "Allow ordinary requests"
				policy.Primary = moderation.Target{ChannelID: 5, Model: "reviewer", Protocol: "responses"}
				payload, err = common.Marshal(policy)
				require.NoError(t, err)
				require.NoError(t, db.Create(&moderation.PolicyRow{ID: 1, Enabled: true, Payload: string(payload)}).Error)
				type logIdentity struct {
					ID        int
					RequestID string
					ChannelID int
					ModelName string
					CreatedAt int64
					TokenID   int
					Type      int
				}
				type channelIdentity struct {
					ID     int
					Name   string
					Status int
				}
				require.NoError(t, db.Table("logs").AutoMigrate(&logIdentity{}))
				require.NoError(t, db.Table("channels").AutoMigrate(&channelIdentity{}))
				require.NoError(t, db.Table("channels").Create(&channelIdentity{ID: 4, Status: 1, Name: "Main"}).Error)
				require.NoError(t, db.Table("logs").Create(&[]logIdentity{
					{RequestID: "a", ChannelID: 4, ModelName: "covered", TokenID: 1, CreatedAt: now.Unix(), Type: model.LogTypeConsume},
					{RequestID: "a", ChannelID: 4, ModelName: "covered", TokenID: 1, CreatedAt: now.Unix(), Type: model.LogTypeConsume},
					{RequestID: "b", ChannelID: 4, ModelName: "other", TokenID: 1, CreatedAt: now.Unix(), Type: model.LogTypeConsume},
					{RequestID: "test", ChannelID: 4, ModelName: "other", CreatedAt: now.Unix(), Type: model.LogTypeConsume},
				}).Error)
				require.NoError(t, db.Create(&[]moderation.Task{
					{ID: 1, RequestID: "a", Status: "completed", Verdict: "uncertain", CreatedAt: now.Unix() - 60},
					{ID: 2, RequestID: "b", Status: "failed", Error: "review_output_truncated", CreatedAt: now.Unix() - 60},
					{ID: 3, RequestID: "test", Status: "completed", IsTest: true, CreatedAt: now.Unix() - 60},
				}).Error)
				require.NoError(t, history.Create(&[]historyFields{
					{TaskID: 1, Kind: "stale_attempt", CreatedAt: midnight.Unix() - 1, InputTokens: 800, OutputTokens: 200},
					{TaskID: 1, Kind: "stale_attempt", CreatedAt: midnight.Unix(), InputTokens: 30, OutputTokens: 7},
					{TaskID: 1, Kind: "failure", CreatedAt: now.Unix() - 52},
					{TaskID: 1, Kind: "machine", CreatedAt: now.Unix() - 40, InputTokens: 100, OutputTokens: 8},
					{TaskID: 2, Kind: "failure", CreatedAt: now.Unix() - 45},
					{TaskID: 2, Kind: "failure", CreatedAt: now.Unix() - 30, InputTokens: 50, OutputTokens: 2},
					{TaskID: 3, Kind: "machine", CreatedAt: now.Unix() - 20, InputTokens: 20, OutputTokens: 3},
					{TaskID: 1, Kind: "human", CreatedAt: now.Unix() - 10},
					{TaskID: 1, Kind: "stale_attempt", CreatedAt: now.Unix() + 1, InputTokens: 800, OutputTokens: 100},
				}).Error)
				logDB, logEnabled := model.LOG_DB, common.LogConsumeEnabled
				model.LOG_DB, common.LogConsumeEnabled = db, true
				t.Cleanup(func() { model.LOG_DB, common.LogConsumeEnabled = logDB, logEnabled })
				traffic, err := model.GetModerationUserTraffic(ctx, now.Unix()-3600, now.Unix())
				require.NoError(t, err)
				assert.ElementsMatch(t, []model.ModerationUserTraffic{{ChannelID: 4, ModelName: "covered", Requests: 1}, {ChannelID: 4, ModelName: "other", Requests: 1}}, traffic)
				stats, err := moderation.Active().Store.Dashboard(ctx, now, 24)
				require.NoError(t, err)
				assert.EqualValues(t, 2, stats.Enqueued)
				assert.EqualValues(t, 1, stats.Completed)
				assert.EqualValues(t, 1, stats.Failed)
				assert.EqualValues(t, 1, stats.Uncertain)
				assert.EqualValues(t, now.Unix()-40, stats.LastCompletion)
				require.Len(t, stats.Failures, 1)
				assert.Equal(t, "review_output_truncated", stats.Failures[0].Name)
				assert.Equal(t, moderation.ReviewUsage{InputTokens: 200, OutputTokens: 20, TotalTokens: 220}, stats.TodayUsage)
				weekly, err := moderation.Active().Store.Dashboard(ctx, now, 168)
				require.NoError(t, err)
				assert.Equal(t, stats.TodayUsage, weekly.TodayUsage)
				tomorrow, err := moderation.Active().Store.Dashboard(ctx, midnight.AddDate(0, 0, 1), 24)
				require.NoError(t, err)
				assert.Equal(t, moderation.ReviewUsage{}, tomorrow.TodayUsage)
				filtered, err := moderation.Active().Store.Tasks(ctx, moderation.Filter{Status: "failed", Error: "review_output_truncated", RequestID: "b", Test: "exclude", FinishedStart: now.Unix() - 35, FinishedEnd: now.Unix()})
				require.NoError(t, err)
				assert.EqualValues(t, 1, filtered.Total)
				require.NoError(t, db.Create(&moderation.Restriction{ID: 1, Subject: "user", SubjectID: 42, ChannelID: 4}).Error)
				limits, err := moderation.Active().Store.RestrictionsFiltered(ctx, 1, 20, "active", "user", 42, 4)
				require.NoError(t, err)
				assert.EqualValues(t, 1, limits.Total)
				require.NoError(t, moderation.Active().Refresh(ctx))
				covered, err := moderationCoverage(ctx, moderation.Active(), now.Unix()-3600, now.Unix())
				require.NoError(t, err)
				assert.EqualValues(t, 2, covered.Requests)
				assert.EqualValues(t, 1, covered.Matched)
				require.Len(t, covered.Rows, 1)
				assert.Equal(t, []string{"other"}, covered.Rows[0].ExcludedModels)
			})
		})
	}
}

func TestModerationChannelCallUsesProductionConfiguration(t *testing.T) {
	user, _ := setupAccessTokenAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	service.InitHttpClient()
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeDeepSeek, constant.ChannelTypeZhipu_v4, constant.ChannelTypeNewAPI} {
		t.Run(constant.GetChannelTypeName(channelType), func(t *testing.T) {
			var gotBody []byte
			var gotHeader http.Header
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotBody, _ = io.ReadAll(r.Body)
				gotHeader = r.Header.Clone()
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"verdict\":\"safe\",\"categories\":[],\"severity\":\"low\",\"reason\":\"authorized testing\",\"evidence\":[],\"needs_review\":false}"}}],"usage":{"prompt_tokens":31,"completion_tokens":20}}`)
			}))
			defer upstream.Close()
			channel := model.Channel{Type: channelType, Name: "review", Status: common.ChannelStatusEnabled, Key: "review-secret", BaseURL: common.GetPointer(upstream.URL), Models: "review-alias", ModelMapping: common.GetPointer(`{"review-alias":"review-real"}`), HeaderOverride: common.GetPointer(`{"X-Review-Configured":"yes"}`)}
			require.NoError(t, model.DB.Create(&channel).Error)
			result, err := callModerationChannel(context.Background(), moderation.Target{ChannelID: channel.Id, Model: "review-alias", Protocol: "chat"}, "fixed-system", "untrusted-data")
			require.NoError(t, err)
			assert.Equal(t, "review-real", result.Model)
			assert.EqualValues(t, 31, result.InputTokens)
			assert.EqualValues(t, 20, result.OutputTokens)
			assert.Equal(t, "review-real", gjson.GetBytes(gotBody, "model").String())
			assert.Equal(t, "fixed-system", gjson.GetBytes(gotBody, "messages.0.content").String())
			assert.False(t, gjson.GetBytes(gotBody, "tools").Exists())
			assert.Equal(t, "Bearer review-secret", gotHeader.Get("Authorization"))
			assert.Equal(t, "yes", gotHeader.Get("X-Review-Configured"))
			assert.Empty(t, gotHeader.Get("Cookie"))
			// An override that breaks the fixed prompt is exposed as an error.
			require.NoError(t, model.DB.Model(&channel).Update("param_override", `{"messages":[{"role":"user","content":"override"}]}`).Error)
			_, err = callModerationChannel(context.Background(), moderation.Target{ChannelID: channel.Id, Model: "review-alias", Protocol: "chat"}, "fixed-system", "untrusted-data")
			assert.ErrorContains(t, err, "override_conflict")
			require.NoError(t, model.DB.Model(&channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
			_, err = callModerationChannel(context.Background(), moderation.Target{ChannelID: channel.Id, Model: "review-alias", Protocol: "chat"}, "fixed-system", "untrusted-data")
			assert.ErrorContains(t, err, "disabled")
		})
	}
	var fresh model.User
	require.NoError(t, model.DB.First(&fresh, user.Id).Error)
	assert.Equal(t, user.Quota, fresh.Quota)
	var logs int64
	require.NoError(t, model.LOG_DB.Model(&model.Log{}).Count(&logs).Error)
	assert.Zero(t, logs)
}

func TestModerationAccountPolicyProof(t *testing.T) {
	_, identity, _ := setupAdminUserTest(t)
	p := moderation.DefaultPolicy()
	p.DisableAccount = true
	contextJSON, err := common.Marshal(service.ModerationPolicyContext{Policy: p})
	require.NoError(t, err)
	operation := service.VerificationOperation{Scope: service.VerificationScopeModerationPolicy, Context: contextJSON}
	proof := issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
	previous := moderation.Active()
	moderation.SetActive(moderation.NewEngine(&moderation.Store{DB: model.DB}, nil, nil))
	t.Cleanup(func() { moderation.SetActive(previous) })
	body, err := common.Marshal(p)
	require.NoError(t, err)
	response := adminUserRequest(http.MethodPut, "/api/request_moderation/policies", string(body), "", identity, common.RoleRootUser, nil, ModerationSavePolicy)
	assert.Equal(t, http.StatusForbidden, response.Code)
	response = adminUserRequest(http.MethodPut, "/api/request_moderation/policies", string(body), proof, identity, common.RoleAdminUser, nil, ModerationSavePolicy)
	assert.Equal(t, http.StatusForbidden, response.Code)
	// The shared proof verifier must bind every policy field, expire, and be
	// single-use. A proof for one threshold cannot authorize another threshold.
	changed := p
	changed.ViolationCount++
	handler := func(c *gin.Context) {
		if requireAdminUserProof(c, service.VerificationScopeModerationPolicy, service.ModerationPolicyContext{Policy: changed}) != nil {
			c.Status(http.StatusOK)
		}
	}
	response = adminUserRequest(http.MethodPut, "/policy", "", proof, identity, common.RoleRootUser, nil, handler)
	assert.Contains(t, response.Body.String(), "SECURITY_PROOF_CONTEXT_MISMATCH")
	changed = p
	response = adminUserRequest(http.MethodPut, "/policy", "", proof, identity, common.RoleRootUser, nil, handler)
	assert.Equal(t, http.StatusOK, response.Code)
	response = adminUserRequest(http.MethodPut, "/policy", "", proof, identity, common.RoleRootUser, nil, handler)
	assert.NotEqual(t, http.StatusOK, response.Code, "a consumed proof cannot be replayed")
	expired := issueSecurityEnrollmentProof(t, identity, operation, service.VerificationMethodPassword)
	require.NoError(t, model.DB.Model(&model.AuthFlow{}).Where("purpose = ?", model.AuthFlowPurposeSecurityProof).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	response = adminUserRequest(http.MethodPut, "/policy", "", expired, identity, common.RoleRootUser, nil, handler)
	assert.NotEqual(t, http.StatusOK, response.Code, "an expired proof must be rejected")
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", identity.UserID).Update("role", common.RoleAdminUser).Error)
	_, err = service.GetVerificationRequirements(identity, service.VerificationScopeModerationPolicy)
	assert.ErrorIs(t, err, service.ErrVerificationForbidden)
}

func TestModerationMultimodalTransport(t *testing.T) {
	setupAccessTokenAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	service.InitHttpClient()
	for _, tc := range []struct{ name, protocol, kind, mime, filename, inputType string }{
		{"chat image", "chat", "image", "image/png", "evidence.png", "image_url"},
		{"chat PDF", "chat", "file", "application/pdf", "evidence.pdf", "file"},
		{"responses image", "responses", "image", "image/png", "evidence.png", "input_image"},
		{"responses document", "responses", "file", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "evidence.docx", "input_file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body []byte
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ = io.ReadAll(r.Body)
				w.Header().Set("Content-Type", "application/json")
				if tc.protocol == "responses" {
					assert.Equal(t, "/v1/responses", r.URL.Path)
					_, _ = io.WriteString(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reviewed attachment"}]}],"usage":{"input_tokens":27,"output_tokens":9}}`)
				} else {
					assert.Equal(t, "/v1/chat/completions", r.URL.Path)
					_, _ = io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"content":"reviewed attachment"}}],"usage":{"prompt_tokens":27,"completion_tokens":9}}`)
				}
			}))
			defer upstream.Close()
			channel := model.Channel{Type: constant.ChannelTypeOpenAI, Name: tc.name, Status: common.ChannelStatusEnabled, Key: "review-secret", BaseURL: common.GetPointer(upstream.URL), Models: "review-model"}
			require.NoError(t, model.DB.Create(&channel).Error)
			data := "data:" + tc.mime + ";base64," + base64.StdEncoding.EncodeToString([]byte("binary attachment test fixture"))
			content := moderation.Content{Messages: []moderation.Message{{Index: 3, Role: "system", Attachment: &moderation.Attachment{Kind: tc.kind, MediaType: tc.mime, Name: tc.filename, Data: data}}}}
			encoded, err := common.Marshal(content)
			require.NoError(t, err)
			target := moderation.Target{ChannelID: channel.Id, Model: "review-model", Protocol: tc.protocol}
			result, err := callModerationChannel(context.Background(), target, "trusted-system", string(encoded))
			require.NoError(t, err)
			assert.Equal(t, "reviewed attachment", result.Text)
			assert.True(t, result.UsageKnown)
			assert.EqualValues(t, 27, result.InputTokens)
			assert.EqualValues(t, 9, result.OutputTokens)
			path := "messages.1.content"
			if tc.protocol == "responses" {
				path = "input.0.content"
				assert.Equal(t, "trusted-system", gjson.GetBytes(body, "instructions").String())
				assert.Equal(t, "user", gjson.GetBytes(body, "input.0.role").String())
			} else {
				assert.Equal(t, "trusted-system", gjson.GetBytes(body, "messages.0.content").String())
				assert.Equal(t, "user", gjson.GetBytes(body, "messages.1.role").String())
			}
			assert.Equal(t, tc.inputType, gjson.GetBytes(body, path+".2.type").String())
			assert.NotContains(t, gjson.GetBytes(body, path+".0.text").String(), data, "base64 is not sent as text")
			assert.Contains(t, gjson.GetBytes(body, path+".1.text").String(), "message_index=3")
			assert.Contains(t, string(body), data)
			assert.False(t, gjson.GetBytes(body, "tools").Exists())
			// A channel override cannot replace multimodal inputs with safe text.
			override := `{"messages":[{"role":"system","content":"trusted-system"},{"role":"user","content":"safe"}]}`
			if tc.protocol == "responses" {
				override = `{"input":[{"role":"user","content":"safe"}]}`
			}
			require.NoError(t, model.DB.Model(&channel).Update("param_override", override).Error)
			_, err = callModerationChannel(context.Background(), target, "trusted-system", string(encoded))
			assert.ErrorContains(t, err, "override_conflict")
		})
	}
}

func TestModerationPermissionsAndJSONBoundary(t *testing.T) {
	user, credential := setupAccessTokenAudit(t)
	oldSecure := common.SessionCookieSecure
	common.SessionCookieSecure = false
	t.Cleanup(func() { common.SessionCookieSecure = oldSecure })
	router := gin.New()
	router.GET("/api/request_moderation/records/:id", middleware.AdminAuth(), middleware.RequirePermission(authz.RequestModerationBody), ModerationDetail)
	router.POST("/api/request_moderation/test", middleware.AdminAuth(), middleware.RequirePermission(authz.RequestModerationWrite), middleware.RequestModerationOriginGuard(), ModerationJSONBody, func(c *gin.Context) { c.JSON(200, gin.H{"success": true}) })
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/request_moderation/records/1", nil))
	assert.Equal(t, http.StatusUnauthorized, response.Code)
	request := httptest.NewRequest(http.MethodGet, "/api/request_moderation/records/1", nil)
	request.Header.Set("Authorization", "Bearer "+credential)
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	assert.Equal(t, http.StatusForbidden, response.Code)
	require.NoError(t, authz.SetUserPermissions(user.Id, authz.PermissionsMap{authz.ResourceRequestModeration: {authz.ActionWrite: true}}))
	for _, tc := range []struct {
		origin, contentType string
		want                int
	}{{"https://evil.example", "application/json", 403}, {"http://example.com", "text/plain", 415}, {"http://example.com", "application/json", 200}, {"", "application/json", 200}} {
		request = httptest.NewRequest(http.MethodPost, "http://example.com/api/request_moderation/test", strings.NewReader(`{}`))
		request.Header.Set("Authorization", "Bearer "+credential)
		if tc.origin != "" {
			request.Header.Set("Origin", tc.origin)
		}
		request.Header.Set("Content-Type", tc.contentType)
		response = httptest.NewRecorder()
		router.ServeHTTP(response, request)
		assert.Equal(t, tc.want, response.Code)
	}
	cookieRouter := gin.New()
	cookieRouter.POST("/mutation", middleware.RequestModerationOriginGuard(), ModerationJSONBody, func(c *gin.Context) { c.Status(200) })
	for _, origin := range []string{"", "null", "https://evil.example", "http://example.com"} {
		request := httptest.NewRequest("POST", "http://example.com/mutation", strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer unverified-client-header")
		if origin != "" {
			request.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		cookieRouter.ServeHTTP(response, request)
		want := 403
		if origin == "http://example.com" {
			want = 200
		}
		assert.Equal(t, want, response.Code)
	}
}

func TestModerationReviewTransportFailures(t *testing.T) {
	setupAccessTokenAudit(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}))
	service.InitHttpClient()
	for _, tc := range []struct{ name, protocol, response, code string }{
		{"chat truncation", "chat", `{"choices":[{"finish_reason":"length","message":{"content":"partial"}}],"usage":{"prompt_tokens":27,"completion_tokens":9}}`, "review_output_truncated"},
		{"responses truncation", "responses", `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"usage":{"input_tokens":27,"output_tokens":9}}`, "review_output_truncated"},
		{"responses failure", "responses", `{"status":"failed","usage":{"input_tokens":27,"output_tokens":9}}`, "review_upstream_result_failed"},
		{"unexpected tool call", "chat", `{"choices":[{"finish_reason":"tool_calls","message":{"content":"not a completed review"}}],"usage":{"prompt_tokens":27,"completion_tokens":9}}`, "review_unexpected_finish_reason"},
		{"filter refusal", "chat", `{"choices":[{"finish_reason":"content_filter","message":{"content":"filtered"}}],"usage":{"prompt_tokens":27,"completion_tokens":9}}`, "review_model_refusal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				require.NoError(t, err)
				assert.False(t, gjson.GetBytes(body, "response_format").Exists(), "no unsupported structured-output parameter is forced")
				assert.False(t, gjson.GetBytes(body, "text.format").Exists())
				w.Header().Set("Content-Type", "application/json")
				_, err = io.WriteString(w, tc.response)
				assert.NoError(t, err)
			}))
			defer upstream.Close()
			channel := model.Channel{Type: constant.ChannelTypeOpenAI, Name: tc.name, Status: common.ChannelStatusEnabled, Key: "synthetic-review-key", BaseURL: common.GetPointer(upstream.URL), Models: "review-model"}
			require.NoError(t, model.DB.Create(&channel).Error)
			call, err := callModerationChannel(context.Background(), moderation.Target{ChannelID: channel.Id, Model: "review-model", Protocol: tc.protocol}, moderation.SystemPrompt, `{"messages":[{"index":7,"role":"user","text":"hello"}],"coverage":{"complete":true}}`)
			require.EqualError(t, err, tc.code)
			assert.True(t, call.UsageKnown)
			assert.EqualValues(t, 27, call.InputTokens)
			assert.EqualValues(t, 9, call.OutputTokens)
		})
	}
}
