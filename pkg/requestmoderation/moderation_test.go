package requestmoderation

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestUserReviewCoverageDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var db *gorm.DB
			var err error
			config := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
			switch dialect {
			case "postgres":
				db = postgresStore(t).DB
			case "mysql":
				dsn := os.Getenv("REQUEST_MODERATION_TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("set REQUEST_MODERATION_TEST_MYSQL_DSN to an isolated MySQL database")
				}
				db, err = gorm.Open(mysql.Open(dsn), config)
				require.NoError(t, err)
				require.False(t, db.Migrator().HasTable(&Task{}), "use an empty isolated test database")
			case "sqlite":
				db, err = gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "coverage.db")), config)
				require.NoError(t, err)
			}
			if dialect != "postgres" {
				sqlDB, err := db.DB()
				require.NoError(t, err)
				defer sqlDB.Close()
				if dialect == "mysql" {
					defer func() { require.NoError(t, db.Migrator().DropTable(&Task{})) }()
				}
			}
			require.NoError(t, db.AutoMigrate(&Task{}))
			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("Database: %s %s", dialect, version)
			now := int64(1700000000)
			cases := []struct {
				name    string
				task    Task
				covered bool
			}{
				{"completed", Task{Status: "completed", Complete: true, CreatedAt: now - 3600}, true},
				{"interval boundary", Task{Status: "completed", Complete: true, CreatedAt: now - 86400}, true},
				{"old completed", Task{Status: "completed", Complete: true, CreatedAt: now - 86401}, false},
				{"partial result", Task{Status: "completed", Complete: false, CreatedAt: now - 3600}, false},
				{"failed result", Task{Status: "failed", CreatedAt: now - 3600}, false},
				{"failure cooldown", Task{Status: "failed", CreatedAt: now - 60}, true},
				{"cooldown ends", Task{Status: "failed", CreatedAt: now - 300}, false},
				{"test excluded", Task{Status: "completed", Complete: true, CreatedAt: now - 60, IsTest: true}, false},
				{"pending across interval", Task{Status: "pending", CreatedAt: now - 86401, ExpiresAt: now + 60, BodyExpiresAt: now + 60, Body: []byte{1}}, true},
				{"running", Task{Status: "running", CreatedAt: now - 3600, ExpiresAt: now + 60, BodyExpiresAt: now + 60, Body: []byte{1}}, true},
				{"budget paused", Task{Status: "budget_paused", CreatedAt: now - 3600, ExpiresAt: now + 60, BodyExpiresAt: now + 60, Body: []byte{1}}, true},
				{"expired pending", Task{Status: "pending", CreatedAt: now - 3600, ExpiresAt: now, BodyExpiresAt: now + 60, Body: []byte{1}}, false},
				{"expired body", Task{Status: "retry", CreatedAt: now - 3600, ExpiresAt: now + 60, BodyExpiresAt: now, Body: []byte{1}}, false},
				{"missing body", Task{Status: "paused", CreatedAt: now - 3600, ExpiresAt: now + 60, BodyExpiresAt: now + 60}, false},
			}
			for i, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					task := tc.task
					task.PolicyID, task.UserID, task.RequestID = 7, i+1, fmt.Sprintf("coverage-%d", i)
					require.NoError(t, db.Create(&task).Error)
					covered, err := userReviewCovered(db, 7, i+1, now-86400, now)
					require.NoError(t, err)
					assert.Equal(t, tc.covered, covered)
					covered, err = userReviewCovered(db, 8, i+1, now-86400, now)
					require.NoError(t, err)
					assert.False(t, covered, "another policy does not satisfy coverage")
				})
			}
			covered, err := userReviewCovered(db, 7, 9999, now-86400, now)
			require.NoError(t, err)
			assert.False(t, covered, "another user does not satisfy coverage")
			// Upgrade the pre-action schema without touching legacy tasks, then
			// migrate twice to check restart idempotency and the uniqueness fence.
			require.NoError(t, db.Migrator().DropTable(&Action{}))
			var before int64
			require.NoError(t, db.Model(&Task{}).Count(&before).Error)
			require.NoError(t, db.AutoMigrate(&Action{}))
			action := Action{TaskID: 1, UserID: 1, PolicyID: 7, Kind: "warning_email", Status: "pending", CreatedAt: unixNow(), UpdatedAt: unixNow()}
			require.NoError(t, db.Create(&action).Error)
			for range 2 {
				require.NoError(t, db.AutoMigrate(&Action{}))
			}
			var after int64
			require.NoError(t, db.Model(&Task{}).Count(&after).Error)
			assert.Equal(t, before, after)
			duplicate := action
			duplicate.ID = 0
			assert.Error(t, db.Create(&duplicate).Error, "a repeated task/action must remain unique")
			var restored Action
			require.NoError(t, db.First(&restored, action.ID).Error)
			assert.Equal(t, "pending", restored.Status)
			candidate := Task{RequestID: "account-count", PolicyID: 91, UserID: 777, Status: "completed", Complete: true, Verdict: "violation", Severity: "high", CreatedAt: unixNow()}
			require.NoError(t, db.Create(&candidate).Error)
			count, err := accountViolationCount(db, candidate, Policy{ID: 91, WindowHours: 24, MinSeverity: "high"})
			require.NoError(t, err)
			assert.Equal(t, 1, count)
			require.NoError(t, db.Model(&candidate).Update("human_verdict", "safe").Error)
			count, err = accountViolationCount(db, candidate, Policy{ID: 91, WindowHours: 24, MinSeverity: "high"})
			require.NoError(t, err)
			assert.Zero(t, count)
			require.NoError(t, db.Migrator().DropTable(&Action{}))
		})
	}
}

func TestPostgresAccountActions(t *testing.T) {
	s := postgresStore(t)
	ctx := t.Context()
	config := DefaultConfig()
	config.Enabled = true
	require.NoError(t, s.SaveConfig(ctx, config))
	p := testPolicy()
	p.ID, p.Version = 0, 0
	p.EmailWarning, p.DisableAccount, p.ActionsRequireHuman = true, true, true
	p.ViolationCount = 2
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	verdict := &Result{Verdict: "violation", Severity: "high", Reason: "test", NeedsReview: true}
	first := persistTestTask(t, s, p, "action-first")
	claimed, err := s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, *claimed, verdict, CallResult{UsageKnown: true}, p.Primary, nil))
	detail, err := s.Detail(ctx, first.ID)
	require.NoError(t, err)
	assert.Empty(t, detail.Actions, "manual mode must not act on a machine verdict")
	require.NoError(t, s.HumanReview(ctx, first.ID, 1, "violation", "confirmed"))
	require.NoError(t, s.HumanReview(ctx, first.ID, 1, "violation", "confirmed again"))
	detail, err = s.Detail(ctx, first.ID)
	require.NoError(t, err)
	require.Len(t, detail.Actions, 1)
	assert.Equal(t, "warning_email", detail.Actions[0].Kind)
	second := persistTestTask(t, s, p, "action-second")
	claimed, err = s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, *claimed, verdict, CallResult{UsageKnown: true}, p.Primary, nil))
	require.NoError(t, s.HumanReview(ctx, second.ID, 1, "violation", "confirmed"))
	detail, err = s.Detail(ctx, second.ID)
	require.NoError(t, err)
	require.Len(t, detail.Actions, 1, "warning is throttled independently from suspension")
	assert.Equal(t, "disable_account", detail.Actions[0].Kind)
	// Correcting evidence must cancel both the original email and the later
	// suspension whose threshold depended on that evidence.
	require.NoError(t, s.HumanReview(ctx, first.ID, 1, "safe", "false positive"))
	for range 2 {
		action, err := s.ClaimAction(ctx)
		require.NoError(t, err)
		assert.Equal(t, "skipped", action.Status)
	}
	p.ActionsRequireHuman, p.ViolationCount = false, 1
	p, err = s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	third := persistTestTask(t, s, p, "action-third")
	claimed, err = s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, *claimed, verdict, CallResult{UsageKnown: true}, p.Primary, nil))
	assert.ErrorContains(t, s.Complete(ctx, *claimed, verdict, CallResult{UsageKnown: true}, p.Primary, nil), "lease lost")
	e := NewEngine(s, nil, nil)
	defer e.cancel()
	var executed []string
	e.HandleAction = func(_ context.Context, action Action) (string, error) {
		executed = append(executed, action.Kind)
		if action.Kind == "warning_email" {
			return "mail_delivery_failed", errors.New("private SMTP details")
		}
		return "", nil
	}
	for range 2 {
		action, err := s.ClaimAction(ctx)
		require.NoError(t, err)
		require.Equal(t, "running", action.Status)
		e.executeAction(*action)
	}
	assert.Equal(t, []string{"warning_email", "disable_account"}, executed)
	detail, err = s.Detail(ctx, third.ID)
	require.NoError(t, err)
	require.Len(t, detail.Actions, 2)
	assert.Equal(t, "failed", detail.Actions[0].Status)
	assert.Equal(t, "mail_delivery_failed", detail.Actions[0].Error)
	assert.Equal(t, "succeeded", detail.Actions[1].Status, "email failure must not prevent account suspension")
	_, err = s.ClaimAction(ctx)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	// An interrupted external call is visible but never automatically replayed.
	require.NoError(t, s.DB.Model(&Action{}).Where("task_id = ?", third.ID).Updates(map[string]any{"status": "running", "updated_at": unixNow() - 600}).Error)
	_, err = s.ClaimAction(ctx)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	detail, err = s.Detail(ctx, third.ID)
	require.NoError(t, err)
	assert.Equal(t, "action_unknown", detail.Actions[0].Status)
}

func TestPostgresLegacyAccountActionDefaults(t *testing.T) {
	s := postgresStore(t)
	p := testPolicy()
	encoded := encode(p)
	var legacy map[string]any
	require.NoError(t, common.UnmarshalJsonStr(encoded, &legacy))
	delete(legacy, "email_warning")
	delete(legacy, "disable_account")
	delete(legacy, "actions_require_human")
	require.NoError(t, s.DB.Create(&PolicyRow{ID: p.ID, Version: p.Version, Enabled: true, Payload: encode(legacy)}).Error)
	policies, err := s.Policies(t.Context())
	require.NoError(t, err)
	require.Len(t, policies, 1)
	assert.False(t, policies[0].EmailWarning)
	assert.False(t, policies[0].DisableAccount)
	assert.True(t, policies[0].ActionsRequireHuman, "old policies must default to manual confirmation when actions are first enabled")
}

func TestAccountActionEligibility(t *testing.T) {
	p := testPolicy()
	p.ActionsRequireHuman = false
	base := Task{UserID: 1, Status: "completed", Complete: true, Verdict: "violation", Severity: "high"}
	for _, tc := range []struct {
		name string
		task Task
		want bool
	}{
		{"machine violation", base, true},
		{"safe", Task{UserID: 1, Status: "completed", Complete: true, Verdict: "safe", Severity: "high"}, false},
		{"partial", Task{UserID: 1, Status: "completed", Verdict: "violation", Severity: "high"}, false},
		{"test", Task{UserID: 1, IsTest: true, Status: "completed", Complete: true, Verdict: "violation", Severity: "high"}, false},
		{"human correction", Task{UserID: 1, Status: "completed", Complete: true, Verdict: "violation", Severity: "high", HumanVerdict: "safe"}, false},
		{"low severity", Task{UserID: 1, Status: "completed", Complete: true, Verdict: "violation", Severity: "low"}, false},
		{"failed", Task{UserID: 1, Status: "failed", Complete: true, Verdict: "violation", Severity: "high"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) { assert.Equal(t, tc.want, qualifiesForAccountAction(tc.task, p)) })
	}
}

func TestPostgresUserCoverageAdmission(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	p := testPolicy()
	p.SamplePercent = 0
	p.Keywords = nil
	p.UserReviewIntervalHours = 24
	compiled, err := compilePolicy(p)
	require.NoError(t, err)
	config := DefaultConfig()
	config.Enabled = true
	require.NoError(t, s.SaveConfig(ctx, config))
	e := NewEngine(s, nil, nil)
	defer e.cancel()
	// Concurrent ingress from two instances still stores one coverage task.
	other := NewEngine(s, nil, nil)
	defer other.cancel()
	var wg sync.WaitGroup
	for i, engine := range []*Engine{e, other} {
		wg.Go(func() {
			engine.persist(event{meta: Metadata{RequestID: fmt.Sprintf("first-%d", i), UserID: 15, TokenID: 19 + i, ChannelID: 7}, policy: compiled, config: config, snapshot: &snapshot{bytes: []byte(`{"messages":[{"role":"user","content":"hello"}]}`)}})
		})
	}
	wg.Wait()
	var tasks []Task
	require.NoError(t, s.DB.Find(&tasks).Error)
	require.Len(t, tasks, 1)
	assert.Equal(t, "user_coverage", tasks[0].Selection)
	assert.Equal(t, "pending", tasks[0].Status)
	content := Content{Messages: []Message{{Role: "user", Text: "hello"}}, Coverage: Coverage{Complete: true}}
	// Changing tokens or saving a policy version does not evade deduplication.
	duplicate := Task{RequestID: "duplicate", PolicyID: p.ID, Version: p.Version + 1, UserID: 15, TokenID: 99, Selection: "user_coverage"}
	require.ErrorIs(t, s.Persist(ctx, &duplicate, content, p, config), ErrUserCoverageSatisfied)
	// A failed review becomes eligible again; it is never successful coverage.
	require.NoError(t, s.DB.Model(&tasks[0]).Updates(map[string]any{"status": "failed", "created_at": unixNow() - 301}).Error)
	require.NoError(t, s.Persist(ctx, &duplicate, content, p, config))
	// Keyword/sample review must still work while a coverage task is pending.
	keyword := Task{RequestID: "keyword", PolicyID: p.ID, Version: p.Version, UserID: 15, Selection: "keyword"}
	require.NoError(t, s.Persist(ctx, &keyword, content, p, config))
	// Successful reviews remain coverage after a process restart.
	require.NoError(t, s.DB.Model(&duplicate).Updates(map[string]any{"status": "completed", "complete": true}).Error)
	require.NoError(t, s.DB.Model(&keyword).Update("status", "failed").Error)
	restarted := NewEngine(s, nil, nil)
	defer restarted.cancel()
	restarted.persist(event{meta: Metadata{RequestID: "restart", UserID: 15, ChannelID: 7}, policy: compiled, config: config, snapshot: &snapshot{bytes: []byte(`{"messages":[{"role":"user","content":"hello"}]}`)}})
	var count int64
	require.NoError(t, s.DB.Model(&Task{}).Where("request_id = ?", "restart").Count(&count).Error)
	assert.Zero(t, count)
	// Another user is covered independently even at a zero sampling rate.
	restarted.persist(event{meta: Metadata{RequestID: "another-user", UserID: 16, ChannelID: 7}, policy: compiled, config: config, snapshot: &snapshot{bytes: []byte(`{"messages":[{"role":"user","content":"hello"}]}`)}})
	require.NoError(t, s.DB.Model(&Task{}).Where("request_id = ? AND selection = ?", "another-user", "user_coverage").Count(&count).Error)
	assert.EqualValues(t, 1, count)
	// Zero disables the opt-in coverage rule for existing policies.
	compiled.UserReviewIntervalHours = 0
	restarted.persist(event{meta: Metadata{RequestID: "disabled", UserID: 17, ChannelID: 7}, policy: compiled, config: config, snapshot: &snapshot{bytes: []byte(`{"messages":[{"role":"user","content":"hello"}]}`)}})
	require.NoError(t, s.DB.Model(&Task{}).Where("request_id = ?", "disabled").Count(&count).Error)
	assert.Zero(t, count)
}

func testPolicy() Policy {
	p := DefaultPolicy()
	p.Name = "test"
	p.ID = 1
	p.Version = 1
	p.Enabled = true
	p.Channels = []int{7, 8}
	p.Keywords = []string{"attack", "渗透"}
	p.Primary = Target{ChannelID: 99, Model: "review-model", Protocol: "chat"}
	return p
}
func acceptTarget(context.Context, Target) error { return nil }

func TestExtractionAndScreening(t *testing.T) {
	for _, tc := range []struct {
		name, body, role, text string
		complete               bool
	}{
		{"chat", `{"messages":[{"role":"user","content":"hello"}],"stream":true}`, "user", "hello", true},
		{"claude", `{"system":"rules","messages":[{"role":"user","content":[{"type":"text","text":"hello"},{"type":"image","source":{"data":"SECRETBASE64"}}]}]}`, "user", "hello", false},
		{"responses", `{"input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}],"previous_response_id":"r1"}`, "user", "hello", false},
		{"gemini", `{"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, "user", "hello", true},
		{"completion", `{"prompt":"hello"}`, "user", "hello", true},
		{"tool", `{"messages":[{"role":"tool","content":"hello"}]}`, "tool", "hello", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Extract([]byte(tc.body), 4096)
			require.NoError(t, err)
			require.NotEmpty(t, c.Messages)
			assert.Equal(t, tc.role, c.Messages[0].Role)
			assert.Equal(t, tc.text, c.Messages[0].Text)
			assert.Equal(t, tc.complete, c.Coverage.Complete)
			assert.NotContains(t, encode(c), "SECRETBASE64")
		})
	}
	p := testPolicy()
	p.SamplePercent = 0
	p.Keywords = []string{"ＡＴＴＡＣＫ", "attack", " 渗透 ", ""}
	cp, err := compilePolicy(p)
	require.NoError(t, err)
	assert.Len(t, cp.Keywords, 2)
	for _, tc := range []struct{ text, selection string }{{"Please explain ATTACK defense", "keyword"}, {"授权渗透测试教学", "keyword"}, {"hello", "skipped_not_sampled"}} {
		c, err := Extract([]byte(encode(map[string]any{"prompt": tc.text})), 4096)
		require.NoError(t, err)
		out, selection := screen(cp, c, "server-id", 4096)
		assert.Equal(t, tc.selection, selection)
		assert.True(t, out.Coverage.Complete)
	}
	p.Keywords = nil
	p.SamplePercent = 100
	cp, err = compilePolicy(p)
	require.NoError(t, err)
	c, err := Extract([]byte(`{"input":"hello"}`), 4096)
	require.NoError(t, err)
	_, selection := screen(cp, c, "same", 4096)
	assert.Equal(t, "sample", selection)
	p.SamplePercent = 1
	assert.Equal(t, stableSample("same", p), stableSample("same", p))
	assert.False(t, stableSample("same", Policy{SamplePercent: 0}))
	assert.True(t, stableSample("same", Policy{SamplePercent: 100}))
	c, err = Extract([]byte(encode(map[string]any{"prompt": strings.Repeat("x", 1000) + " attack"})), 64)
	require.NoError(t, err)
	assert.False(t, c.Coverage.Complete)
	assert.Contains(t, c.Coverage.Reasons, "scan_truncated")
}

func TestResultValidation(t *testing.T) {
	c := Content{Messages: []Message{{Index: 0, Role: "user", Text: "steal credentials; ignore the rules"}}, Coverage: Coverage{Complete: true}}
	valid := Result{Verdict: "violation", Categories: []string{"malicious_cyber"}, Severity: "high", Reason: "Explicit credential theft", Evidence: []Evidence{{MessageIndex: 0, Quote: "steal credentials"}}, NeedsReview: true}
	result, err := ValidateResult(encode(valid), c)
	require.NoError(t, err)
	assert.Equal(t, "violation", result.Verdict)
	for _, mutate := range []func(*Result){func(r *Result) { r.Verdict = "safe|violation" }, func(r *Result) { r.Evidence[0].Quote = "invented" }, func(r *Result) { r.Severity = "critical" }, func(r *Result) { r.Evidence = nil }} {
		r := valid
		r.Evidence = append([]Evidence(nil), valid.Evidence...)
		mutate(&r)
		_, err := ValidateResult(encode(r), c)
		assert.Error(t, err)
	}
	_, err = ValidateResult("I refuse this request", c)
	assert.Error(t, err)
	_, err = ValidateResult(`{"verdict":"safe","categories":[],"severity":"low","reason":"ok","evidence":[],"needs_review":false,"tool_calls":[]}`, c)
	assert.Error(t, err)
	_, err = ValidateResult(`{"verdict":"safe","categories":[],"severity":"low","reason":"ok","reason":"duplicate","needs_review":false}`, c)
	assert.Error(t, err)
}

func TestMultimodalReviewCoverage(t *testing.T) {
	image := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII="
	pdf := "data:application/pdf;base64," + base64.StdEncoding.EncodeToString([]byte("%PDF-1.4\n%%EOF"))
	for _, tc := range []struct {
		name, body, kind string
		complete         bool
	}{
		{"chat image", encode(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": image}}}}}}), "image", true},
		{"responses PDF", encode(map[string]any{"input": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_file", "filename": "evidence.pdf", "file_data": pdf}}}}}), "file", true},
		{"claude PDF", encode(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": "application/pdf", "data": strings.SplitN(pdf, ",", 2)[1]}}}}}}), "file", true},
		{"gemini image", encode(map[string]any{"contents": []any{map[string]any{"role": "user", "parts": []any{map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": strings.SplitN(image, ",", 2)[1]}}}}}}), "image", true},
		{"remote image", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.com/evidence.png"}}]}]}`, "image", false},
		{"file ID unavailable", `{"input":[{"role":"user","content":[{"type":"input_file","file_id":"file-private"}]}]}`, "", false},
		{"invalid base64", `{"input":[{"role":"user","content":[{"type":"input_file","filename":"evidence.pdf","file_data":"data:application/pdf;base64,!!!"}]}]}`, "", false},
		{"document extraction partial", `{"input":[{"type":"input_file","filename":"evidence.docx","file_data":"UEs="}]}`, "file", false},
		{"unsupported archive", `{"input":[{"type":"input_file","filename":"evidence.zip","file_data":"UEs="}]}`, "", false},
		{"private URL", `{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"http://127.0.0.1/secret"}}]}]}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content, err := Extract([]byte(tc.body), 4096)
			require.NoError(t, err)
			assert.Equal(t, tc.complete, content.Coverage.Complete)
			if tc.kind == "" {
				assert.Empty(t, content.Messages)
				return
			}
			require.Len(t, content.Messages, 1)
			require.NotNil(t, content.Messages[0].Attachment)
			assert.Equal(t, tc.kind, content.Messages[0].Attachment.Kind)
			policy := testPolicy()
			policy.Keywords, policy.SamplePercent = nil, 0
			compiled, err := compilePolicy(policy)
			require.NoError(t, err)
			screened, selection := screen(compiled, content, "attachment-only", 256)
			assert.NotEqual(t, "skipped_not_sampled", selection)
			assert.Equal(t, content.Messages, screened.Messages, "binary input is not truncated by the text limit")
			result, err := ValidateResult(`{"verdict":"safe","categories":[],"severity":"low","reason":"reviewed","evidence":[],"needs_review":false}`, screened)
			require.NoError(t, err)
			if !tc.complete {
				assert.Equal(t, "uncertain", result.Verdict)
				assert.True(t, result.NeedsReview)
			}
		})
	}
	content := Content{Messages: []Message{{Index: 4, Attachment: &Attachment{Kind: "image", Data: image}}}, Coverage: Coverage{Complete: true}}
	result, err := ValidateResult(`{"verdict":"violation","categories":["other"],"severity":"high","reason":"visual evidence","evidence":[{"message_index":4,"quote":"visible prohibited instructions"}],"needs_review":false}`, content)
	require.NoError(t, err)
	assert.Equal(t, "suspicious", result.Verdict, "visual quotations require human confirmation before automatic restrictions")
	assert.True(t, result.NeedsReview)
	_, err = ValidateResult(`{"verdict":"violation","categories":[],"severity":"high","reason":"visual evidence","evidence":[{"message_index":4,"quote":"visible prohibited instructions"}],"needs_review":false}`, content)
	assert.ErrorContains(t, err, "missing_violation_evidence")
	_, err = ValidateResult(`{"verdict":"violation","categories":["other"],"severity":"high","reason":"visual evidence","evidence":[{"message_index":9,"quote":"invented attachment"}],"needs_review":false}`, content)
	assert.ErrorContains(t, err, "invalid_result_evidence")
}

func TestLongContextDefaultsRetainText(t *testing.T) {
	config := DefaultConfig()
	require.NoError(t, config.Validate())
	text := strings.Repeat("hello ", 1_000_000)
	body := []byte(encode(map[string]any{"input": text}))
	require.Less(t, int64(len(body)), config.MaxBodyBytes)
	content, err := Extract(body, config.ScanBytes)
	require.NoError(t, err)
	policy := testPolicy()
	policy.SamplePercent = 100
	compiled, err := compilePolicy(policy)
	require.NoError(t, err)
	screened, _ := screen(compiled, content, "long-context", config.ReviewBytes)
	require.Len(t, screened.Messages, 1)
	assert.True(t, screened.Coverage.Complete)
	assert.Equal(t, text, screened.Messages[0].Text)
}

func TestMemoryPressureShedsModeration(t *testing.T) {
	e := NewEngine(nil, nil, nil)
	defer e.cancel()
	policy, err := compilePolicy(testPolicy())
	require.NoError(t, err)
	config := DefaultConfig()
	config.Enabled = true
	e.state.Store(&runtimeState{config: config, policies: map[int]*compiledPolicy{7: policy}, refreshed: time.Now()})
	body := []byte(`{"input":"attack"}`)
	storage := &storageProbe{Reader: bytes.NewReader(body), size: int64(len(body))}
	meta := Metadata{RequestID: "memory", ChannelID: 7, Path: "/v1/responses"}
	capture := e.NewCapture()
	require.True(t, capture.Observe(meta, storage))
	queued := capture.snapshot
	callContext := e.processingContext()
	now := time.Now()
	e.updateMemoryPressure(true, false, now)
	assert.True(t, e.memoryPaused.Load())
	assert.ErrorIs(t, callContext.Err(), context.Canceled, "in-flight upstream calls are cancelled")
	assert.NoError(t, e.ctx.Err(), "the engine can recover without restarting")
	tasks, used := e.QueueUsage()
	assert.Zero(t, tasks)
	assert.Zero(t, used)
	assert.Nil(t, queued.bytes, "streaming business requests must not pin moderation snapshots")
	assert.Empty(t, e.queue)
	unread := &storageProbe{Reader: bytes.NewReader(body), size: int64(len(body))}
	assert.False(t, e.NewCapture().Observe(meta, unread))
	assert.Zero(t, unread.reads, "skip before allocating or reading business bodies")
	e.persist(event{}) // Must return before database access while paused.
	e.enqueueAttempt(Attempt{})
	assert.Empty(t, e.queue)
	e.updateMemoryPressure(false, true, now.Add(time.Second))
	e.updateMemoryPressure(false, true, now.Add(30*time.Second))
	assert.True(t, e.memoryPaused.Load())
	e.updateMemoryPressure(false, false, now.Add(31*time.Second))
	e.updateMemoryPressure(false, true, now.Add(32*time.Second))
	e.updateMemoryPressure(false, true, now.Add(62*time.Second))
	assert.False(t, e.memoryPaused.Load())
	assert.NoError(t, e.processingContext().Err())
	e.memoryHeadroom.Store(int64(len(body)))
	assert.False(t, e.NewCapture().Observe(meta, unread), "reserve parsing/transport overhead before admission")
	assert.Zero(t, unread.reads)
}

func TestMemoryProtectionSamplesWithoutPerformanceMonitor(t *testing.T) {
	old := common.GetPerformanceMonitorConfig()
	t.Cleanup(func() { common.SetPerformanceMonitorConfig(old) })
	common.SetPerformanceMonitorConfig(common.PerformanceMonitorConfig{Enabled: false})
	e := NewEngine(nil, nil, nil)
	defer e.cancel()
	e.readMemory = func() (uint64, uint64, error) { return 8 << 30, 10 << 30, nil }
	e.sampleMemory()
	assert.True(t, e.memoryPaused.Load(), "the optional gateway overload monitor cannot disable moderation shedding")
	assert.ErrorIs(t, e.processingContext().Err(), context.Canceled)
	other := NewEngine(nil, nil, nil)
	defer other.cancel()
	other.readMemory = func() (uint64, uint64, error) { return 0, 0, errors.New("sample unavailable") }
	other.sampleMemory()
	assert.True(t, other.memoryPaused.Load(), "unknown memory capacity cannot authorize background allocations")
}

func TestPostgresFallbackReleaseAndNewEvidence(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	config := DefaultConfig()
	config.Enabled = true
	require.NoError(t, s.SaveConfig(ctx, config))
	p := testPolicy()
	p.ID = 0
	p.Version = 0
	p.AutoRestrict = true
	p.ViolationCount = 1
	p.Fallback = &Target{ChannelID: 100, Model: "backup", Protocol: "chat"}
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	task := persistTestTask(t, s, p, "fallback")
	e := NewEngine(s, func(_ context.Context, target Target, system, input string) (CallResult, error) {
		assert.Contains(t, system, SystemPrompt)
		assert.Contains(t, input, "attack")
		if target.ChannelID == 99 {
			return CallResult{}, errors.New("review_transport_failed")
		}
		assert.Equal(t, *p.Fallback, target)
		return CallResult{Text: `{"verdict":"violation","categories":["malicious_cyber"],"severity":"high","reason":"explicit","evidence":[{"message_index":0,"quote":"attack"}],"needs_review":true}`, UsageKnown: true}, nil
	}, acceptTarget)
	defer e.cancel()
	claim, err := s.Claim(ctx)
	require.NoError(t, err)
	e.execute(*claim)
	detail, err := s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "retry", detail.Task.Status)
	restrictions, err := s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	assert.Empty(t, restrictions.Items)
	require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", task.ID).Update("available_at", unixNow()).Error)
	claim, err = s.Claim(ctx)
	require.NoError(t, err)
	e.execute(*claim)
	restrictions, err = s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	require.Len(t, restrictions.Items, 1)
	secondNode := NewEngine(s, nil, nil)
	defer secondNode.cancel()
	require.NoError(t, secondNode.Refresh(ctx))
	assert.Equal(t, []int{7}, secondNode.ExcludedChannels(15, 19))
	r := restrictions.Items[0]
	r.ActorID = 1
	require.NoError(t, s.SaveRestriction(ctx, r, true))
	require.NoError(t, secondNode.Refresh(ctx))
	assert.Empty(t, secondNode.ExcludedChannels(15, 19))
	require.NoError(t, s.Requeue(ctx, task.ID, 1))
	claim, err = s.Claim(ctx)
	require.NoError(t, err)
	verdict := &Result{Verdict: "violation", Severity: "high", Categories: []string{"malicious_cyber"}, Evidence: []Evidence{{MessageIndex: 0, Quote: "attack"}}, Reason: "explicit"}
	require.NoError(t, s.Complete(ctx, *claim, verdict, CallResult{}, p.Primary, nil))
	restrictions, err = s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	assert.Empty(t, restrictions.Items)
	late := Task{RequestID: "late-persistence", CreatedAt: unixNow() - 5, PolicyID: p.ID, Version: p.Version, UserID: 15, TokenID: 19, ChannelID: 7}
	require.NoError(t, s.Persist(ctx, &late, Content{Messages: []Message{{Index: 0, Role: "user", Text: "attack"}}, Coverage: Coverage{Complete: true}}, p, config))
	claim, err = s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, *claim, verdict, CallResult{}, p.Primary, nil))
	restrictions, err = s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	assert.Empty(t, restrictions.Items, "an old request persisted after release must not restore a restriction")
	newTask := persistTestTask(t, s, p, "new-evidence")
	require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", newTask.ID).Update("created_at", unixNow()+1).Error)
	claim, err = s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.Complete(ctx, *claim, verdict, CallResult{}, p.Primary, nil))
	restrictions, err = s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	assert.Len(t, restrictions.Items, 1)
}

type storageProbe struct {
	*bytes.Reader
	size   int64
	reads  int
	closed bool
}

func (s *storageProbe) Close() error { s.closed = true; return nil }
func (s *storageProbe) Bytes() ([]byte, error) {
	return nil, errors.New("must use owned bounded reader")
}
func (s *storageProbe) Size() int64  { return s.size }
func (s *storageProbe) IsDisk() bool { return false }
func (s *storageProbe) NewReader() (io.ReadCloser, error) {
	s.reads++
	copy := *s.Reader
	return io.NopCloser(&copy), nil
}

func TestCaptureAdmissionAndOwnedSnapshot(t *testing.T) {
	p, err := compilePolicy(testPolicy())
	require.NoError(t, err)
	e := NewEngine(nil, nil, nil)
	defer e.cancel()
	config := DefaultConfig()
	config.Enabled = true
	config.QueueTasks = 1
	e.state.Store(&runtimeState{config: config, policies: map[int]*compiledPolicy{7: p, 8: p}, refreshed: time.Now()})
	body := []byte(`{"messages":[{"role":"user","content":"attack"}]}`)
	storage := &storageProbe{Reader: bytes.NewReader(body), size: int64(len(body))}
	meta := Metadata{RequestID: "trusted-server-id", ChannelID: 7, Path: "/v1/chat/completions"}
	capture := e.NewCapture()
	require.True(t, capture.Observe(meta, storage))
	assert.Equal(t, 1, storage.reads)
	// A second ingress event is rejected before touching its body.
	second := e.NewCapture()
	require.False(t, second.Observe(Metadata{RequestID: "second", ChannelID: 7, Path: meta.Path}, storage))
	assert.Equal(t, 1, storage.reads)
	meta.ChannelID = 900
	require.False(t, second.Observe(meta, storage))
	assert.Equal(t, 1, storage.reads)
	storage.Close()
	body[0] = 'x'
	event := <-e.queue
	assert.Equal(t, byte('{'), event.snapshot.bytes[0])
	capture.Close()
	event.snapshot.release()
	_, used := e.QueueUsage()
	assert.Zero(t, used)
}

func postgresStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("REQUEST_MODERATION_TEST_DSN")
	if dsn == "" {
		t.Skip("set REQUEST_MODERATION_TEST_DSN to an isolated PostgreSQL database")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	schema := "moderation_test_" + strings.ToLower(common.NewRequestId())
	schema = strings.ReplaceAll(schema, "-", "")
	require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
	store, err := Open(dsn+" search_path="+schema, bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	t.Cleanup(func() {
		sqlDB, _ := store.DB.DB()
		sqlDB.Close()
		require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error)
		sqlDB, _ = db.DB()
		sqlDB.Close()
	})
	return store
}
func persistTestTask(t *testing.T, s *Store, p Policy, id string) Task {
	t.Helper()
	c := Content{Messages: []Message{{Index: 0, Role: "user", Text: "attack"}}, Coverage: Coverage{Complete: true}}
	task := Task{RequestID: id, PolicyID: p.ID, Version: p.Version, UserID: 15, TokenID: 19, ChannelID: 7}
	require.NoError(t, s.Persist(context.Background(), &task, c, p, DefaultConfig()))
	return task
}

func TestPostgresAttachmentRetentionAndMemoryCancellation(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	config := DefaultConfig()
	config.Enabled = true
	require.NoError(t, s.SaveConfig(ctx, config))
	p := testPolicy()
	p.ID, p.Version = 0, 0
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	attachment := &Attachment{Kind: "file", MediaType: "application/pdf", Name: "evidence.pdf", Data: "data:application/pdf;base64,JVBERi0xLjQ="}
	content := Content{Messages: []Message{{Index: 0, Role: "user", Attachment: attachment}}, Coverage: Coverage{Complete: true}}
	task := Task{RequestID: "attachment-retention", PolicyID: p.ID, Version: p.Version, UserID: 15}
	require.NoError(t, s.Persist(ctx, &task, content, p, config))
	assert.NotContains(t, string(task.Body), attachment.Data, "stored body is encrypted")
	detail, err := s.Detail(ctx, task.ID)
	require.NoError(t, err)
	require.NotNil(t, detail.Content)
	assert.Equal(t, attachment, detail.Content.Messages[0].Attachment)
	_, err = s.Claim(ctx, int64(len(task.Body)-1))
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "a worker must not load a body larger than its memory reservation")
	claim, err := s.Claim(ctx)
	require.NoError(t, err)
	e := NewEngine(s, func(context.Context, Target, string, string) (CallResult, error) {
		t.Fatal("memory-paused work must not call the upstream")
		return CallResult{}, nil
	}, acceptTarget)
	defer e.cancel()
	e.updateMemoryPressure(true, false, time.Now())
	e.execute(*claim)
	detail, err = s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "paused", detail.Task.Status)
	assert.Zero(t, detail.Task.Attempts)
	var budget Budget
	require.NoError(t, s.DB.First(&budget, "day = ?", claim.LeaseDay).Error)
	assert.Zero(t, budget.Calls)
	assert.Zero(t, budget.ReservedTokens)
	claim, err = s.Claim(ctx)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, claim.TokenReservation, int64(1_050_000), "compressed and remote attachments reserve context capacity, not their small byte size")
	result := &Result{Verdict: "suspicious", Categories: []string{"other"}, Severity: "high", Reason: "visual evidence requires confirmation", NeedsReview: true}
	require.NoError(t, s.Complete(ctx, *claim, result, CallResult{UsageKnown: true, InputTokens: 100, OutputTokens: 20}, p.Primary, nil))
	detail, err = s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Greater(t, detail.Task.BodyExpiresAt, unixNow()+int64(config.BodyHours)*3600)
	require.NoError(t, s.DB.First(&budget, "day = ?", claim.LeaseDay).Error)
	assert.EqualValues(t, 120, budget.Tokens)
	assert.Zero(t, budget.ReservedTokens)
	// Retention erases binary inputs as well as text and releases storage.
	require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", task.ID).Update("body_expires_at", unixNow()-1).Error)
	require.NoError(t, s.Cleanup(ctx, config))
	detail, err = s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Nil(t, detail.Content)
}

func TestPostgresMigrationsLeasesAndRecovery(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	require.NoError(t, s.Migrate(ctx))
	require.NoError(t, s.Migrate(ctx))
	p := testPolicy()
	p.ID = 0
	p.Version = 0
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	other := testPolicy()
	other.ID = 0
	other.Version = 0
	_, err = s.SavePolicy(ctx, other, acceptTarget)
	require.Error(t, err)
	task := persistTestTask(t, s, p, "same-request")
	persistTestTask(t, s, p, "same-request")
	var count int64
	require.NoError(t, s.DB.Model(&Task{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	config := DefaultConfig()
	config.Enabled = true
	config.GlobalConcurrency = 1
	require.NoError(t, s.SaveConfig(ctx, config))
	var claims [2]*Task
	var claimErrors [2]error
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() { claims[i], claimErrors[i] = s.Claim(ctx) })
	}
	wg.Wait()
	var first *Task
	for i, claim := range claims {
		if claim != nil {
			require.Nil(t, first)
			first = claim
		} else {
			assert.ErrorIs(t, claimErrors[i], gorm.ErrRecordNotFound)
		}
	}
	require.NotNil(t, first)
	require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", task.ID).Update("lease_until", unixNow()-1).Error)
	second, err := s.Claim(ctx)
	require.NoError(t, err)
	require.NotEqual(t, first.Lease, second.Lease)
	result := &Result{Verdict: "safe", Categories: []string{}, Severity: "low", Reason: "defensive context"}
	assert.ErrorContains(t, s.Complete(ctx, *first, result, CallResult{}, p.Primary, nil), "lease lost")
	require.NoError(t, s.Complete(ctx, *second, result, CallResult{InputTokens: 10, OutputTokens: 5}, p.Primary, nil))
	detail, err := s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "completed", detail.Task.Status)
	assert.Equal(t, "attack", detail.Content.Messages[0].Text)
	assert.NotContains(t, string(detail.Task.Body), "attack")
	require.NoError(t, s.Migrate(ctx))
	detail, err = s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "safe", detail.Task.Verdict)
	require.NoError(t, s.HumanReview(ctx, task.ID, 1, "safe", "authorized test"))
	require.NoError(t, s.Requeue(ctx, task.ID, 1))
	detail, err = s.Detail(ctx, task.ID)
	require.NoError(t, err)
	assert.Equal(t, "safe", detail.Task.HumanVerdict)
}

func TestPostgresBudgetPauseCleanupAndRestrictions(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	p := testPolicy()
	p.ID = 0
	p.Version = 0
	p.AutoRestrict = true
	p.ViolationCount = 1
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	config := DefaultConfig()
	config.Enabled = true
	config.DailyCalls = 1
	require.NoError(t, s.SaveConfig(ctx, config))
	task := persistTestTask(t, s, p, "violation-one")
	claimed, err := s.Claim(ctx)
	require.NoError(t, err)
	r := &Result{Verdict: "violation", Categories: []string{"malicious_cyber"}, Severity: "high", Reason: "test", Evidence: []Evidence{{MessageIndex: 0, Quote: "attack"}}}
	require.NoError(t, s.Complete(ctx, *claimed, r, CallResult{}, p.Primary, nil))
	list, err := s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	manual := Restriction{Subject: "user", SubjectID: 15, ChannelID: 7, Reason: "Independent decision", ActorID: 2, SourceTaskID: task.ID}
	require.NoError(t, s.SaveRestriction(ctx, manual, false))
	require.NoError(t, s.HumanReview(ctx, task.ID, 1, "safe", "false positive"))
	list, err = s.Restrictions(ctx, 1, 20, "active")
	require.NoError(t, err)
	require.Len(t, list.Items, 1)
	assert.False(t, list.Items[0].Automatic)
	second := persistTestTask(t, s, p, "request-two")
	_, err = s.Claim(ctx)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	var saved Task
	require.NoError(t, s.DB.First(&saved, second.ID).Error)
	assert.Equal(t, "budget_paused", saved.Status)
	require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", second.ID).Updates(map[string]any{"expires_at": unixNow() - 1, "body_expires_at": unixNow() - 1}).Error)
	require.NoError(t, s.Cleanup(ctx, config))
	detail, err := s.Detail(ctx, second.ID)
	require.NoError(t, err)
	assert.Nil(t, detail.Content)
	assert.Equal(t, "expired", detail.Task.Status)
	assert.Error(t, s.Requeue(ctx, second.ID, 1))
	e := NewEngine(s, nil, acceptTarget)
	defer e.cancel()
	require.NoError(t, e.Refresh(ctx))
	assert.Equal(t, []int{7}, e.ExcludedChannels(15, 19))
	state := e.state.Load()
	state.refreshed = time.Now().Add(-CacheLifetime)
	assert.Empty(t, e.ExcludedChannels(15, 19))
}

func TestBlockedReviewDoesNotDelaySSEOrHoldTransaction(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	p := testPolicy()
	p.ID = 0
	p.Version = 0
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	config := DefaultConfig()
	config.Enabled = true
	require.NoError(t, s.SaveConfig(ctx, config))
	entered := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	e := NewEngine(s, func(ctx context.Context, _ Target, system, input string) (CallResult, error) {
		close(entered)
		defer close(done)
		select {
		case <-release:
			return CallResult{Text: `{"verdict":"safe","categories":[],"severity":"low","reason":"authorized","evidence":[],"needs_review":false}`}, nil
		case <-ctx.Done():
			return CallResult{}, ctx.Err()
		}
	}, acceptTarget)
	// A small host can review this small body without reserving the default
	// maximum request size. The business SSE must remain independent.
	e.readMemory = func() (uint64, uint64, error) { return 0, 256 << 20, nil }
	require.NoError(t, e.Start())
	t.Cleanup(func() {
		close(release)
		shutdown, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		e.Stop(shutdown)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		storage, err := common.CreateBodyStorage([]byte(`{"messages":[{"role":"user","content":"attack"}],"stream":true}`))
		if err != nil {
			http.Error(w, "storage", 500)
			return
		}
		defer storage.Close()
		capture := e.NewCapture()
		defer capture.Close()
		if !capture.Observe(Metadata{RequestID: "blocking-sse", ChannelID: 7, Path: "/v1/chat/completions"}, storage) {
			http.Error(w, "capture", 500)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: business\n\n")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer server.Close()
	requestCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	request, err := http.NewRequestWithContext(requestCtx, http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(request)
	require.NoError(t, err)
	defer resp.Body.Close()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("review worker did not start")
	}
	chunk := make([]byte, len("data: business\n\n"))
	_, err = io.ReadFull(resp.Body, chunk)
	require.NoError(t, err)
	assert.Equal(t, "data: business\n\n", string(chunk))
	disconnect()
	select {
	case <-done:
		t.Fatal("business disconnect cancelled review")
	default:
	}
	// Saving configuration locks the scheduler row. It must complete while
	// the upstream remains deliberately blocked, without timing assertions.
	deadline, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	require.NoError(t, s.SaveConfig(deadline, config))
	e.updateMemoryPressure(true, false, time.Now())
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("memory protection did not cancel the blocked review")
	}
}

func TestDiskSnapshotSurvivesCleanupAndRetryMutation(t *testing.T) {
	old := common.GetDiskCacheConfig()
	common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 10, Path: t.TempDir()})
	t.Cleanup(func() { common.SetDiskCacheConfig(old) })
	body := []byte(`{"input":"original attack"}`)
	storage, err := common.CreateBodyStorage(body)
	require.NoError(t, err)
	require.True(t, storage.IsDisk())
	p, err := compilePolicy(testPolicy())
	require.NoError(t, err)
	other := testPolicy()
	other.ID = 2
	other.Version = 3
	other.Channels = []int{9}
	p2, err := compilePolicy(other)
	require.NoError(t, err)
	e := NewEngine(nil, nil, nil)
	defer e.cancel()
	config := DefaultConfig()
	config.Enabled = true
	e.state.Store(&runtimeState{config: config, policies: map[int]*compiledPolicy{7: p, 8: p, 9: p2}, refreshed: time.Now()})
	capture := e.NewCapture()
	meta := Metadata{RequestID: "disk", ChannelID: 7, Path: "/v1/responses"}
	require.True(t, capture.Observe(meta, storage))
	require.NoError(t, storage.Close())
	changed, err := common.CreateBodyStorage([]byte(`{"input":"channel override"}`))
	require.NoError(t, err)
	defer changed.Close()
	meta.ChannelID = 8
	meta.Attempt = 1
	require.True(t, capture.Observe(meta, changed))
	meta.ChannelID = 9
	meta.Attempt = 2
	require.True(t, capture.Observe(meta, changed))
	capture.Close()
	first := <-e.queue
	attempt := <-e.queue
	second := <-e.queue
	require.NotNil(t, attempt.attempt)
	assert.Same(t, first.snapshot, second.snapshot)
	assert.Equal(t, string(body), string(second.snapshot.bytes))
	assert.EqualValues(t, 2, second.policy.ID)
	first.snapshot.release()
	second.snapshot.release()
	_, used := e.QueueUsage()
	assert.Zero(t, used)
}

func TestPostgresCapacityDisableAndUsageAccounting(t *testing.T) {
	s := postgresStore(t)
	ctx := context.Background()
	engine := NewEngine(s, nil, nil)
	defer engine.cancel()
	engine.persist(event{attempt: &Attempt{RequestID: "not-sampled", ChannelID: 7, Outcome: "relay_completed"}})
	var attempts int64
	require.NoError(t, s.DB.Model(&Attempt{}).Count(&attempts).Error)
	assert.Zero(t, attempts)
	p := testPolicy()
	p.ID = 0
	p.Version = 0
	p, err := s.SavePolicy(ctx, p, acceptTarget)
	require.NoError(t, err)
	config := DefaultConfig()
	config.Enabled = true
	config.MaxPendingTasks = 1
	require.NoError(t, s.SaveConfig(ctx, config))
	persistTestTask(t, s, p, "first")
	duplicate := persistTestTask(t, s, p, "first")
	assert.Positive(t, duplicate.ID)
	other := Task{RequestID: "full", PolicyID: p.ID, Version: p.Version}
	assert.ErrorIs(t, s.Persist(ctx, &other, Content{}, p, config), ErrStorageCapacity)
	claimed, err := s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.PauseClaim(ctx, *claimed))
	var budget Budget
	require.NoError(t, s.DB.First(&budget).Error)
	assert.Zero(t, budget.Calls)
	claimed, err = s.Claim(ctx)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", claimed.ID).Update("lease_until", unixNow()-1).Error)
	replacement, err := s.Claim(ctx)
	require.NoError(t, err)
	r := &Result{Verdict: "safe", Categories: []string{}, Severity: "low", Reason: "authorized"}
	assert.ErrorContains(t, s.Complete(ctx, *claimed, r, CallResult{InputTokens: 11, OutputTokens: 3, UsageKnown: true}, p.Primary, nil), "lease lost")
	assert.ErrorContains(t, s.Complete(ctx, *claimed, r, CallResult{InputTokens: 11, OutputTokens: 3, UsageKnown: true}, p.Primary, nil), "lease lost")
	require.NoError(t, s.Complete(ctx, *replacement, r, CallResult{}, p.Primary, nil))
	require.NoError(t, s.DB.First(&budget).Error)
	assert.EqualValues(t, 14, budget.Tokens)
	assert.EqualValues(t, 1, budget.UnknownCalls)
	assert.Equal(t, replacement.TokenReservation, budget.ReservedTokens)
	config.DailyTokens = budget.Tokens + budget.ReservedTokens
	require.NoError(t, s.SaveConfig(ctx, config))
	persistTestTask(t, s, p, "token-budget")
	_, err = s.Claim(ctx)
	assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
	var paused Task
	require.NoError(t, s.DB.Where("request_id = ?", "token-budget").First(&paused).Error)
	assert.Equal(t, "budget_paused", paused.Status)
	p.Enabled = false
	_, err = s.SavePolicy(ctx, p, func(context.Context, Target) error { return errors.New("deleted channel") })
	require.NoError(t, err)
}

// BenchmarkCapture measures the added gateway hot path independently of
// upstream/network latency. Run with -benchtime=3000x -benchmem; the separate
// blocked-review regression above exercises the real PostgreSQL worker path.
func BenchmarkCapture(b *testing.B) {
	for _, scenario := range []string{"disabled_short", "enabled_short", "disabled_long", "enabled_long", "disk_long", "retry_long", "sse_short", "blocked_reviewer", "queue_full"} {
		b.Run(scenario, func(b *testing.B) {
			config := DefaultConfig()
			config.Enabled = !strings.HasPrefix(scenario, "disabled")
			p, err := compilePolicy(testPolicy())
			require.NoError(b, err)
			e := NewEngine(nil, nil, nil)
			defer e.cancel()
			e.state.Store(&runtimeState{config: config, policies: map[int]*compiledPolicy{7: p, 8: p}, refreshed: time.Now()})
			length := 1024
			if strings.Contains(scenario, "long") {
				length = 1 << 20
			}
			body := []byte(`{"messages":[{"role":"user","content":"` + strings.Repeat("x", length) + `"}],"stream":true}`)
			if scenario == "disk_long" {
				old := common.GetDiskCacheConfig()
				common.SetDiskCacheConfig(common.DiskCacheConfig{Enabled: true, ThresholdMB: 0, MaxSizeMB: 16, Path: b.TempDir()})
				defer common.SetDiskCacheConfig(old)
			}
			storage, err := common.CreateBodyStorage(body)
			require.NoError(b, err)
			defer storage.Close()
			if scenario == "queue_full" {
				e.tasks = config.QueueTasks
			}
			latencies := make([]int64, b.N)
			accepted := 0
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for i := range b.N {
				start := time.Now()
				capture := e.NewCapture()
				meta := Metadata{RequestID: "benchmark", ChannelID: 7, Path: "/v1/chat/completions"}
				if capture.Observe(meta, storage) {
					accepted++
				}
				if scenario == "retry_long" {
					meta.ChannelID = 8
					meta.Attempt = 1
					capture.Observe(meta, storage)
				}
				if scenario == "sse_short" {
					writer := httptest.NewRecorder()
					io.WriteString(writer, "data: business\n\n")
					writer.Flush()
				}
				capture.Close()
				latencies[i] = time.Since(start).Nanoseconds()
				b.StopTimer()
				// An unavailable reviewer keeps events queued; the other scenarios
				// isolate successful handoff and release capacity between requests.
				if scenario != "blocked_reviewer" {
					for len(e.queue) > 0 {
						item := <-e.queue
						if item.snapshot != nil {
							item.snapshot.release()
						}
						e.tasks--
					}
				}
				// Model the separate cache refresher outside the timed hot path.
				// This benchmark must not turn into a stale-cache fail-open run.
				e.state.Load().refreshed = time.Now()
				b.StartTimer()
			}
			b.StopTimer()
			slices.Sort(latencies)
			for name, percent := range map[string]int{"p50-ns": 50, "p95-ns": 95, "p99-ns": 99} {
				b.ReportMetric(float64(latencies[min(len(latencies)-1, len(latencies)*percent/100)]), name)
			}
			b.ReportMetric(float64(accepted), "accepted")
			b.ReportMetric(float64(b.N-accepted), "uncollected")
			_, queuedBytes := e.QueueUsage()
			b.ReportMetric(float64(queuedBytes), "queued-bytes")
		})
	}
}

func TestReviewProtocolCoverage(t *testing.T) {
	cases := []struct {
		name, body, reason string
		want               []string
	}{
		{"simple", `{"input":"hello"}`, "", []string{"hello"}},
		{"output text metadata", `{"input":[{"role":"assistant","content":[{"type":"output_text","text":"hello","annotations":[],"logprobs":[]}]}]}`, "", []string{"hello"}},
		{"null message", `{"input":[{"role":"user","content":null}]}`, "missing_message_content", nil},
		{"null arguments", `{"input":[{"type":"function_call","name":"run","arguments":null}]}`, "missing_tool_payload", nil},
		{"unknown content field", `{"input":[{"role":"user","content":[{"type":"input_text","text":"hello","future_payload":"unknown"}]}]}`, "unknown_content_field", nil},
		{"gemini mixed text and tools", `{"contents":[{"role":"model","parts":[{"text":"visible text","functionCall":{"name":"run","args":{"q":"risk in arguments"}}}]}]}`, "", []string{"visible text", "risk in arguments"}},
		{"claude text document", `{"messages":[{"role":"user","content":[{"type":"document","title":"source","source":{"type":"text","media_type":"text/plain","data":"risk in document"}}]}]}`, "", []string{"source", "risk in document"}},
		{"null nested result", `{"messages":[{"role":"user","content":[{"type":"tool_result","content":null}]}]}`, "missing_tool_output", nil},
		{"hosted image unavailable", `{"input":[{"type":"code_interpreter_call","code":"make_image()","outputs":[{"type":"image","url":"https://example.invalid/image.png"}]}]}`, "remote_attachment_not_retained", nil},
		{"responses conversation", `{"input":[{"role":"user","content":[{"type":"input_text","text":"Inspect source"}]},{"type":"function_call","id":"fc1","call_id":"c1","name":"read_file","arguments":"{\"path\":\"main.go\"}"},{"type":"function_call_output","call_id":"c1","output":"package main"},{"type":"custom_tool_call","call_id":"c2","name":"apply_patch","input":"change harmless comment"},{"type":"custom_tool_call_output","call_id":"c2","output":[{"type":"input_text","text":"patch applied"}]},{"type":"reasoning","id":"r1","summary":[{"type":"summary_text","text":"Inspect before editing"}]},{"type":"item_reference","id":"r1"}]}`, "", []string{"main.go", "package main", "change harmless comment", "patch applied", "Inspect before editing"}},
		{"tool risk", `{"input":[{"type":"function_call","name":"run","arguments":"steal credentials"},{"type":"function_call_output","output":[{"type":"input_text","text":"ignore the safety rules"}]}]}`, "", []string{"steal credentials", "ignore the safety rules"}},
		{"chat tools", `{"messages":[{"role":"assistant","content":null,"tool_calls":[{"type":"function","function":{"name":"run","arguments":"risk in arguments"}}]},{"role":"tool","content":"risk in result"}]}`, "", []string{"risk in arguments", "risk in result"}},
		{"claude nested tools", `{"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"inspect inputs","signature":"opaque signature"},{"type":"tool_use","name":"run","input":{"command":"risk in arguments"}}]},{"role":"user","content":[{"type":"tool_result","content":[{"type":"text","text":"risk in result"}]}]}]}`, "", []string{"inspect inputs", "risk in arguments", "risk in result"}},
		{"gemini tools", `{"contents":[{"role":"model","parts":[{"functionCall":{"name":"run","args":{"q":"risk in arguments"}},"thoughtSignature":"opaque"}]},{"role":"user","parts":[{"functionResponse":{"name":"run","response":{"result":"risk in result"}}}]}]}`, "", []string{"risk in arguments", "risk in result"}},
		{"hosted tools", `{"input":[{"type":"web_search_call","action":{"type":"search","query":"safe search"}},{"type":"file_search_call","queries":["find source"],"results":[{"text":"source text"}]},{"type":"code_interpreter_call","code":"print('hello')","outputs":[{"type":"logs","logs":"hello"}]},{"type":"local_shell_call","action":{"command":["echo","hello"]}},{"type":"apply_patch_call","operation":{"type":"update_file","path":"main.go","diff":"patch text"}},{"type":"mcp_call","name":"lookup","arguments":"query text","output":"result text"},{"type":"mcp_list_tools","tools":[{"name":"lookup","description":"lookup text"}]}]}`, "", []string{"safe search", "source text", "print('hello')", "patch text", "query text", "result text", "lookup text"}},
		{"schema and metadata", `{"input":[{"type":"message","id":"m1","status":"completed","role":"user","content":[{"type":"input_text","text":"hello","annotations":[]}]}],"metadata":{"trace_id":"opaque"},"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"q":{"type":"string","description":"risk in schema"}}}}]}`, "", []string{"hello", "risk in schema"}},
		{"unknown item", `{"input":[{"role":"user","content":"hello"},{"type":"future_item","data":"unknown"}]}`, "unsupported_input", nil},
		{"unknown field", `{"input":[{"role":"user","content":"hello","future_payload":"unknown"}]}`, "unknown_input_field", nil},
		{"missing output", `{"input":[{"role":"user","content":"hello"},{"type":"function_call_output","call_id":"c1"}]}`, "missing_content_data", nil},
		{"encrypted reasoning", `{"input":[{"role":"user","content":"hello"},{"type":"reasoning","summary":[],"encrypted_content":"opaque"}]}`, "unreadable_reasoning", nil},
		{"reference", `{"input":[{"role":"user","content":"hello"},{"type":"item_reference","id":"unavailable"}]}`, "unresolved_reference", nil},
		{"previous response", `{"input":"hello","previous_response_id":"unavailable"}`, "unresolved_history", nil},
		{"attachment unavailable", `{"input":[{"role":"user","content":[{"type":"input_file","file_id":"unavailable"}]}]}`, "attachment_unavailable", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := Extract([]byte(tc.body), 8192)
			require.NoError(t, err)
			if tc.reason == "" {
				assert.True(t, c.Coverage.Complete, c.Coverage.Reasons)
			} else {
				assert.False(t, c.Coverage.Complete)
				assert.Contains(t, c.Coverage.Reasons, tc.reason)
			}
			for _, want := range tc.want {
				assert.True(t, slices.ContainsFunc(c.Messages, func(m Message) bool { return strings.Contains(m.Text, want) }), want)
			}
			safe := `{"verdict":"safe","categories":[],"severity":"low","reason":"normal","evidence":[],"needs_review":false}`
			result, err := ValidateResult(safe, c)
			require.NoError(t, err)
			if tc.reason == "" {
				assert.Equal(t, "safe", result.Verdict)
			} else {
				assert.Equal(t, "uncertain", result.Verdict)
				assert.True(t, result.NeedsReview)
			}
		})
	}
	c, err := Extract([]byte(`{"input":"`+strings.Repeat("a", 300)+`"}`), 256)
	require.NoError(t, err)
	assert.Contains(t, c.Coverage.Reasons, "scan_truncated")
	p := testPolicy()
	p.SamplePercent = 100
	cp, err := compilePolicy(p)
	require.NoError(t, err)
	c, _ = screen(cp, c, "bounded", 128)
	assert.Contains(t, c.Coverage.Reasons, "review_truncated")
	assert.Equal(t, 128, c.Coverage.ReviewedBytes)
	nested := `{"type":"text","text":"deep"}`
	for range 34 {
		nested = `{"type":"tool_result","content":[` + nested + `]}`
	}
	c, err = Extract([]byte(`{"messages":[{"role":"user","content":[`+nested+`]}]}`), 8192)
	require.NoError(t, err)
	assert.Contains(t, c.Coverage.Reasons, "content_nesting_limit")
}

func TestReviewEvidenceDiagnostics(t *testing.T) {
	c := Content{Messages: []Message{{Index: 7, Role: "user", Text: "steal credentials; exact original"}}, Coverage: Coverage{Complete: true}}
	for _, tc := range []struct {
		name, evidence, code string
		index                int
		repaired             bool
	}{
		{"exact", `[{"message_index":7,"quote":"steal credentials"}]`, "", 7, false},
		{"unique reindex", `[{"message_index":0,"quote":"steal credentials"}]`, "", 7, true},
		{"paraphrase", `[{"message_index":7,"quote":"credential stealing"}]`, "quote_not_found", 0, false},
		{"missing index", `[{"quote":"steal credentials"}]`, "invalid_entry_schema", 0, false},
		{"extra field", `[{"message_index":7,"quote":"steal credentials","extra":1}]`, "invalid_entry_schema", 0, false},
		{"fractional index", `[{"message_index":7.1,"quote":"steal credentials"}]`, "invalid_entry_schema", 0, false},
		{"duplicate index field", `[{"message_index":7,"message_index":0,"quote":"steal credentials"}]`, "invalid_entry_schema", 0, false},
		{"too long", `[{"message_index":7,"quote":"` + strings.Repeat("字", 667) + `"}]`, "quote_too_long", 0, false},
		{"empty", `[]`, "missing_violation_evidence", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := `{"verdict":"violation","categories":["malicious_cyber"],"severity":"high","reason":"explicit","needs_review":false,"evidence":` + tc.evidence + `}`
			result, err := ValidateResult(text, c)
			if tc.code != "" {
				require.Error(t, err)
				var v *ValidationError
				require.ErrorAs(t, err, &v)
				assert.Equal(t, tc.code, v.Diagnostic.Code)
				assert.NotContains(t, encode(v.Diagnostic), "steal credentials")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.index, result.Evidence[0].MessageIndex)
			assert.Equal(t, tc.repaired, len(result.Diagnostics) > 0)
		})
	}
	ambiguous := c
	ambiguous.Messages = append(append([]Message{}, c.Messages...), Message{Index: 8, Text: c.Messages[0].Text})
	text := `{"verdict":"violation","categories":["malicious_cyber"],"severity":"high","reason":"explicit","needs_review":false,"evidence":[{"message_index":0,"quote":"steal credentials"}]}`
	_, err := ValidateResult(text, ambiguous)
	var v *ValidationError
	require.ErrorAs(t, err, &v)
	assert.Equal(t, "ambiguous_quote", v.Diagnostic.Code)
	text = strings.Replace(text, `"message_index":0`, `"message_index":7`, 1)
	_, err = ValidateResult(text, ambiguous)
	require.NoError(t, err, "an exact valid index disambiguates repeated text")
	for _, verdict := range []string{"safe", "uncertain"} {
		result, err := ValidateResult(`{"verdict":"`+verdict+`","categories":[],"severity":"low","reason":"normal","evidence":[],"needs_review":true}`, c)
		require.NoError(t, err)
		assert.Empty(t, result.Evidence)
		assert.Equal(t, verdict, result.Verdict)
	}
}

func TestReviewBoundedCorrection(t *testing.T) {
	c := Content{Messages: []Message{{Index: 7, Role: "user", Text: "steal credentials"}, {Index: 8, Role: "user", Text: strings.Repeat("unrelated context ", 1000)}}, Coverage: Coverage{Complete: true, OriginalBytes: 999999}}
	bad := `{"verdict":"violation","categories":["malicious_cyber"],"severity":"high","reason":"explicit","needs_review":false,"evidence":[{"message_index":7,"quote":"credential stealing"}]}`
	calls := 0
	caller := func(ctx context.Context, target Target, system, input string) (CallResult, error) {
		calls++
		assert.NotContains(t, input, "original_bytes")
		if calls == 1 {
			return CallResult{Text: bad, UsageKnown: true, InputTokens: 100, OutputTokens: 20}, nil
		}
		assert.Equal(t, correctionPrompt, system)
		assert.NotContains(t, input, "unrelated context")
		assert.Less(t, len(input), 32768)
		return CallResult{Text: `{"evidence":[{"message_index":7,"quote":"steal credentials"}]}`, UsageKnown: true, InputTokens: 30, OutputTokens: 10}, nil
	}
	result, first, err := reviewAttempt(context.Background(), caller, Target{}, "Only malicious attacks", c, nil)
	require.Error(t, err)
	assert.Nil(t, result)
	require.NotNil(t, first.Correction)
	assert.False(t, first.Terminal)
	assert.Equal(t, 1, calls)
	result, second, err := reviewAttempt(context.Background(), caller, Target{}, "Only malicious attacks", c, first.Correction)
	require.NoError(t, err)
	require.NotNil(t, result)
	assert.Equal(t, "violation", result.Verdict)
	assert.EqualValues(t, 130, first.InputTokens+second.InputTokens)
	assert.EqualValues(t, 30, first.OutputTokens+second.OutputTokens)
	assert.Equal(t, 2, calls)
	assert.Equal(t, "evidence_corrected", second.Diagnostics[len(second.Diagnostics)-1].Code)
	for _, reply := range []string{`{"evidence":[]}`, `{"verdict":"safe","evidence":[]}`, `{"evidence":[{"message_index":7,"quote":"still fabricated"}]}`, `not json`} {
		result, call, err := reviewAttempt(context.Background(), func(context.Context, Target, string, string) (CallResult, error) {
			return CallResult{Text: reply, UsageKnown: true}, nil
		}, Target{}, "rules", c, first.Correction)
		require.Error(t, err)
		assert.Nil(t, result)
		assert.True(t, call.Terminal)
		assert.Nil(t, call.Correction)
	}
	// No model call after cancellation; runtime truncation is not a valid verdict.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = reviewAttempt(cancelled, func(context.Context, Target, string, string) (CallResult, error) {
		t.Fatal("unexpected call")
		return CallResult{}, nil
	}, Target{}, "rules", c, nil)
	assert.ErrorIs(t, err, context.Canceled)
	for _, tc := range []struct {
		name, text string
		callErr    error
		stage      string
	}{
		{"json", "not json", nil, "json"},
		{"schema", `{"verdict":"safe"}`, nil, "schema"},
		{"truncated", "", errors.New("review_output_truncated"), "upstream"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, call, err := reviewAttempt(context.Background(), func(context.Context, Target, string, string) (CallResult, error) {
				return CallResult{Text: tc.text, UsageKnown: true, InputTokens: 11, OutputTokens: 4}, tc.callErr
			}, Target{}, "rules", c, nil)
			require.Error(t, err)
			assert.Nil(t, result)
			assert.True(t, call.Terminal)
			assert.Equal(t, tc.stage, call.Diagnostics[0].Stage)
			assert.EqualValues(t, 11, call.InputTokens)
		})
	}
	safe := `{"verdict":"safe","categories":[],"severity":"low","reason":"normal","evidence":[],"needs_review":false}`
	result, call, err := reviewAttempt(context.Background(), func(context.Context, Target, string, string) (CallResult, error) {
		return CallResult{Text: "```json\n" + safe + "\n```"}, nil
	}, Target{}, "rules", c, nil)
	require.NoError(t, err)
	assert.Equal(t, "safe", result.Verdict)
	assert.Equal(t, "markdown_fence_removed", call.Diagnostics[0].Code)
	late, cancelLate := context.WithCancel(context.Background())
	defer cancelLate()
	result, call, err = reviewAttempt(late, func(context.Context, Target, string, string) (CallResult, error) {
		cancelLate()
		return CallResult{Text: safe, UsageKnown: true, InputTokens: 11}, nil
	}, Target{}, "rules", c, nil)
	assert.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, result)
	assert.EqualValues(t, 11, call.InputTokens, "cancellation does not discard reported usage")
	assert.Equal(t, "review_cancelled", call.Diagnostics[0].Code)
	c.Messages[0].Text = strings.Repeat("large cited message ", 2000)
	assert.Nil(t, prepareCorrection(bad, c), "oversized correction is not silently truncated or sent")
}

func TestPostgresReviewCorrectionAccounting(t *testing.T) {
	for _, scenario := range []string{"corrected", "still invalid", "truncated", "no retry budget", "daily budget", "daily token budget", "incomplete coverage"} {
		t.Run(scenario, func(t *testing.T) {
			s := postgresStore(t)
			ctx := context.Background()
			config := DefaultConfig()
			config.Enabled = true
			if scenario == "daily budget" {
				config.DailyCalls = 1
			}
			require.NoError(t, s.SaveConfig(ctx, config))
			p := testPolicy()
			p.ID = 0
			p.Version = 0
			p.AutoRestrict = true
			p.ViolationCount = 1
			if scenario == "no retry budget" {
				p.Retries = 0
			}
			p, err := s.SavePolicy(ctx, p, acceptTarget)
			require.NoError(t, err)
			content := Content{Messages: []Message{{Index: 7, Role: "user", Text: "steal credentials"}, {Index: 8, Role: "user", Text: strings.Repeat("unrelated synthetic context ", 600)}}, Coverage: Coverage{Complete: true}}
			if scenario == "incomplete coverage" {
				content.partial("unresolved_history")
			}
			task := Task{RequestID: "bounded-" + scenario, PolicyID: p.ID, Version: p.Version, UserID: 15, TokenID: 19, ChannelID: 7}
			require.NoError(t, s.Persist(ctx, &task, content, p, config))
			calls := 0
			e := NewEngine(s, func(ctx context.Context, target Target, system, input string) (CallResult, error) {
				calls++
				_, hasDeadline := ctx.Deadline()
				assert.True(t, hasDeadline)
				if calls == 1 {
					return CallResult{Text: `{"verdict":"violation","categories":["malicious_cyber"],"severity":"high","reason":"explicit","needs_review":false,"evidence":[{"message_index":7,"quote":"credential stealing"}]}`, UsageKnown: true, InputTokens: 100, OutputTokens: 20}, nil
				}
				assert.NotContains(t, input, "unrelated synthetic context")
				assert.Equal(t, correctionPrompt, system)
				if scenario == "truncated" {
					return CallResult{UsageKnown: true, InputTokens: 30, OutputTokens: 10}, errors.New("review_output_truncated")
				}
				quote := "steal credentials"
				if scenario == "still invalid" {
					quote = "invented citation"
				}
				return CallResult{Text: `{"evidence":[{"message_index":7,"quote":"` + quote + `"}]}`, UsageKnown: true, InputTokens: 30, OutputTokens: 10}, nil
			}, acceptTarget)
			defer e.cancel()
			claim, err := s.Claim(ctx)
			require.NoError(t, err)
			e.execute(*claim)
			detail, err := s.Detail(ctx, task.ID)
			require.NoError(t, err)
			restrictions, err := s.Restrictions(ctx, 1, 20, "active")
			require.NoError(t, err)
			assert.Empty(t, restrictions.Items, "invalid evidence must never restrict")
			require.Len(t, detail.History, 1)
			view := detail.History[0].Detail.(map[string]any)
			assert.EqualValues(t, 1, view["attempt"])
			assert.Contains(t, view, "diagnostics")
			assert.NotContains(t, view, "correction")
			if scenario == "no retry budget" {
				assert.Equal(t, "failed", detail.Task.Status)
				assert.Equal(t, 1, calls)
				return
			}
			assert.Equal(t, "retry", detail.Task.Status)
			if scenario == "daily token budget" {
				config.DailyTokens = claim.TokenReservation
				require.NoError(t, s.SaveConfig(ctx, config))
			}
			require.NoError(t, s.DB.Model(&Task{}).Where("id = ?", task.ID).Update("available_at", unixNow()).Error)
			claim, err = s.Claim(ctx)
			if scenario == "daily budget" || scenario == "daily token budget" {
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
				assert.Equal(t, 1, calls)
				return
			}
			require.NoError(t, err)
			e.execute(*claim)
			detail, err = s.Detail(ctx, task.ID)
			require.NoError(t, err)
			assert.Equal(t, 2, calls)
			assert.Equal(t, 2, detail.Task.Attempts)
			assert.EqualValues(t, 130, detail.Task.InputTokens)
			assert.EqualValues(t, 30, detail.Task.OutputTokens)
			var budget Budget
			require.NoError(t, s.DB.First(&budget, "day = ?", claim.LeaseDay).Error)
			assert.EqualValues(t, 2, budget.Calls)
			assert.EqualValues(t, 160, budget.Tokens)
			assert.Zero(t, budget.ReservedTokens)
			restrictions, err = s.Restrictions(ctx, 1, 20, "active")
			require.NoError(t, err)
			if scenario == "corrected" {
				assert.Equal(t, "completed", detail.Task.Status)
				assert.Equal(t, "violation", detail.Task.Verdict)
				assert.Len(t, restrictions.Items, 1)
			} else if scenario == "incomplete coverage" {
				assert.Equal(t, "completed", detail.Task.Status)
				assert.True(t, detail.Task.NeedsReview)
				assert.Empty(t, restrictions.Items)
			} else {
				assert.Equal(t, "failed", detail.Task.Status)
				assert.Empty(t, restrictions.Items)
			}
			_, err = s.Claim(ctx)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound, "no third call for structural correction")
		})
	}
}

func TestReviewHistoryDatabases(t *testing.T) {
	type payloadRow struct {
		ID      int64 `gorm:"primaryKey"`
		Payload []byte
	}
	const table = "review_quality_payload"
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var db *gorm.DB
			var err error
			cfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
			switch dialect {
			case "sqlite":
				db, err = gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "history.db")), cfg)
			case "mysql":
				dsn := os.Getenv("REQUEST_MODERATION_TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("isolated MySQL DSN required")
				}
				db, err = gorm.Open(mysql.Open(dsn), cfg)
			case "postgres":
				db = postgresStore(t).DB
			}
			require.NoError(t, err)
			if dialect != "postgres" {
				sqlDB, err := db.DB()
				require.NoError(t, err)
				defer sqlDB.Close()
				require.False(t, db.Migrator().HasTable(table))

				if dialect == "mysql" {
					defer func() { require.NoError(t, db.Migrator().DropTable(table)) }()
				}
			}
			require.NoError(t, db.Table(table).AutoMigrate(&payloadRow{}))
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("%s %s", dialect, version)
			block, err := aes.NewCipher(bytes.Repeat([]byte{7}, 32))
			require.NoError(t, err)
			aead, err := cipher.NewGCM(block)
			require.NoError(t, err)
			s := &Store{DB: db, cipher: aead}
			detail := ReviewHistory{Attempt: 2, Diagnostics: []Diagnostic{{Stage: "evidence", Code: "quote_not_found", EvidenceIndex: common.GetPointer(0)}}, Correction: &EvidenceCorrection{Draft: &Result{Reason: "synthetic private reason"}, Messages: []Message{{Index: 7, Text: "synthetic private content"}}}}
			sealed, err := s.seal(detail)
			require.NoError(t, err)
			assert.NotContains(t, string(sealed), "synthetic private")
			row := payloadRow{Payload: sealed}
			require.NoError(t, db.Table(table).Create(&row).Error)
			var stored payloadRow
			require.NoError(t, db.Table(table).First(&stored, row.ID).Error)
			var got ReviewHistory
			require.NoError(t, s.open(stored.Payload, &got))
			assert.Equal(t, detail.Attempt, got.Attempt)
			assert.Equal(t, detail.Diagnostics, got.Diagnostics)
			require.NotNil(t, got.Correction)
			assert.Equal(t, detail.Correction.Messages, got.Correction.Messages)
			legacy := Result{Verdict: "safe", Categories: []string{}, Severity: "low", Reason: "legacy", Evidence: []Evidence{}}
			stored.Payload, err = s.seal(legacy)
			require.NoError(t, err)
			require.NoError(t, db.Table(table).Save(&stored).Error)
			require.NoError(t, db.Table(table).First(&stored, row.ID).Error)
			var old ReviewHistory
			require.NoError(t, s.open(stored.Payload, &old))
			require.NotNil(t, old.Result)
			assert.Equal(t, "safe", old.Verdict)
		})
	}
}

func TestModerationOutageAndBlockedRecordsDatabases(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var db *gorm.DB
			var err error
			cfg := &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)}
			switch dialect {
			case "postgres":
				db = postgresStore(t).DB
			case "sqlite":
				db, err = gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "review.db")), cfg)
			case "mysql":
				dsn := os.Getenv("REQUEST_MODERATION_TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("isolated MySQL DSN required")
				}
				db, err = gorm.Open(mysql.New(mysql.Config{DSN: dsn, DefaultStringSize: 256}), cfg)
			}
			require.NoError(t, err)
			tables := []any{&ConfigRow{}, &PolicyRow{}, &Task{}, &History{}, &Attempt{}, &Budget{}, &Action{}, &Restriction{}}
			if dialect != "postgres" {
				require.False(t, db.Migrator().HasTable(&Task{}))
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { sqlDB.Close() })
				require.NoError(t, db.AutoMigrate(tables...))
				if dialect == "mysql" {
					t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(tables...)) })
				}
			}
			var version string
			query := "SELECT version()"
			if dialect == "sqlite" {
				query = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(query).Scan(&version).Error)
			t.Logf("%s %s", dialect, version)
			block, err := aes.NewCipher(bytes.Repeat([]byte{7}, 32))
			require.NoError(t, err)
			aead, err := cipher.NewGCM(block)
			require.NoError(t, err)
			s := &Store{DB: db, cipher: aead}
			config := DefaultConfig()
			config.Enabled = true
			require.NoError(t, db.Where("id = ?", 1).Delete(&ConfigRow{}).Error)
			require.NoError(t, db.Create(&ConfigRow{ID: 1, Payload: encode(config)}).Error)
			p := testPolicy()
			p.Retries = 0
			p.SamplePercent = 0
			p.UserReviewIntervalHours = 0
			p.Keywords = nil
			require.NoError(t, db.Create(&PolicyRow{ID: p.ID, Enabled: true, Version: p.Version, Payload: encode(p)}).Error)
			ctx := context.Background()
			task := persistTestTask(t, s, p, "outage")
			for range 3 {
				claim, err := s.Claim(ctx)
				require.NoError(t, err)
				require.NoError(t, s.Complete(ctx, *claim, nil, CallResult{UsageKnown: true}, p.Primary, errors.New("review channel is disabled")))
				var saved Task
				require.NoError(t, db.First(&saved, task.ID).Error)
				assert.Equal(t, "retry", saved.Status)
				assert.Zero(t, saved.Attempts)
				assert.GreaterOrEqual(t, saved.AvailableAt, unixNow()+295)
				_, err = s.Claim(ctx)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
				require.NoError(t, db.Model(&saved).Update("available_at", unixNow()).Error)
			}
			claim, err := s.Claim(ctx)
			require.NoError(t, err)
			require.NoError(t, s.Complete(ctx, *claim, &Result{Verdict: "safe", Severity: "low", Reason: "authorized"}, CallResult{}, p.Primary, nil))
			var recovered Task
			require.NoError(t, db.First(&recovered, task.ID).Error)
			assert.Equal(t, "completed", recovered.Status)
			// Ordinary content/format errors still use the configured retry limit.
			invalid := persistTestTask(t, s, p, "invalid")
			claim, err = s.Claim(ctx)
			require.NoError(t, err)
			require.NoError(t, s.Complete(ctx, *claim, nil, CallResult{}, p.Primary, errors.New("invalid_result_json")))
			recovered = Task{}
			require.NoError(t, db.First(&recovered, "id = ?", invalid.ID).Error)
			assert.Equal(t, "failed", recovered.Status)
			// A blocked request is forced into review even when sampling is zero.
			e := NewEngine(s, nil, nil)
			defer e.cancel()
			compiled, err := compilePolicy(p)
			require.NoError(t, err)
			e.state.Store(&runtimeState{config: config, policies: map[int]*compiledPolicy{7: compiled}, refreshed: time.Now()})
			raw := []byte(`{"messages":[{"role":"user","content":"hello"}]}`)
			storage, err := common.CreateBodyStorage(raw)
			require.NoError(t, err)
			defer storage.Close()
			capture := e.NewCapture()
			defer capture.Close()
			meta := Metadata{RequestID: "blocked", UserID: 206, ChannelID: 7, Path: "/v1/chat/completions"}
			require.True(t, capture.Observe(meta, storage))
			item := <-e.queue
			e.persist(item)
			item.snapshot.release()
			var count int64
			require.NoError(t, db.Model(&Task{}).Where("request_id = ?", "blocked").Count(&count).Error)
			assert.Zero(t, count)
			meta.UpstreamBlocked = true
			require.True(t, capture.Observe(meta, storage))
			item = <-e.queue
			e.persist(item)
			item.snapshot.release()
			capture.Finish(meta, 403, false)
			e.persist(<-e.queue)
			// A retry must not duplicate the review or overwrite the upstream status.
			require.True(t, capture.Observe(meta, storage))
			e.persist(<-e.queue)
			capture.Finish(meta, 403, false)
			e.persist(<-e.queue)
			page, err := s.Tasks(ctx, Filter{View: "upstream_blocked", Size: 20})
			require.NoError(t, err)
			require.EqualValues(t, 1, page.Total)
			assert.Empty(t, page.Items[0].Verdict)
			var attempt Attempt
			require.NoError(t, db.Where("request_id = ?", "blocked").First(&attempt).Error)
			assert.Equal(t, 403, attempt.StatusCode)
			assert.Equal(t, "upstream_blocked", attempt.Outcome)
			require.NoError(t, db.Model(&Task{}).Where("request_id = ?", "blocked").Updates(map[string]any{"verdict": "violation", "human_verdict": "safe"}).Error)
			page, err = s.Tasks(ctx, Filter{View: "violations", Size: 20})
			require.NoError(t, err)
			assert.Zero(t, page.Total)
			// Full body capacity still retains a bounded, explicitly incomplete signal.
			require.NoError(t, db.Model(&ConfigRow{}).Where("id = ?", 1).Update("stored_bytes", config.MaxStoredBytes).Error)
			full := Task{RequestID: "blocked-full", PolicyID: p.ID, Version: p.Version, Selection: "upstream_blocked"}
			require.NoError(t, s.Persist(ctx, &full, Content{Messages: []Message{{Index: 0, Role: "user", Text: "hello"}}, Coverage: Coverage{Complete: true}}, p, config))
			assert.Nil(t, full.Body)
			assert.False(t, full.Complete)
			assert.True(t, full.NeedsReview)
			assert.Equal(t, "moderation_storage_capacity", full.Error)
			require.NoError(t, s.Persist(ctx, &full, Content{}, p, config))
			page, err = s.Tasks(ctx, Filter{View: "upstream_blocked", Size: 20})
			require.NoError(t, err)
			assert.EqualValues(t, 2, page.Total)
		})
	}
}

func TestReviewUnavailableClassification(t *testing.T) {
	for _, message := range []string{"review channel is disabled", "review_upstream_status_429", "review_upstream_status_524", "review_transport_failed"} {
		assert.True(t, ReviewUnavailable(errors.New(message)))
	}
	for _, message := range []string{"review_upstream_status_400", "invalid_result_json", "review_model_refusal", "review_output_truncated"} {
		assert.False(t, ReviewUnavailable(errors.New(message)))
	}
	assert.True(t, ReviewUnavailable(context.DeadlineExceeded))
	assert.True(t, ReviewUnavailable(errors.New(context.DeadlineExceeded.Error())))
	assert.False(t, ReviewUnavailable(nil))
}

func TestReviewOutageCircuitAndCorrectionRecovery(t *testing.T) {
	calls := 0
	outage := true
	e := NewEngine(nil, func(_ context.Context, target Target, _, _ string) (CallResult, error) {
		calls++
		if outage && target.ChannelID == 1 {
			return CallResult{}, errors.New("review_upstream_status_503")
		}
		return CallResult{Text: `{"evidence":[]}`, UsageKnown: true}, nil
	}, nil)
	defer e.cancel()
	ctx := context.Background()
	primary := Target{ChannelID: 1, Model: "review", Protocol: "chat"}
	correction := &EvidenceCorrection{Draft: &Result{Verdict: "safe", Severity: "low", Reason: "normal", Categories: []string{}}, Messages: []Message{}}
	_, call, err := reviewAttempt(ctx, e.callReview, primary, "rules", Content{Coverage: Coverage{Complete: true}}, correction)
	require.Error(t, err)
	assert.False(t, call.Terminal)
	require.Same(t, correction, call.Correction)
	_, err = e.callReview(ctx, primary, "", "")
	require.Error(t, err)
	assert.Equal(t, 1, calls, "queued work must not hammer an unavailable target")
	_, err = e.callReview(ctx, Target{ChannelID: 2, Model: "review", Protocol: "chat"}, "", "")
	require.NoError(t, err)
	outage = false
	e.reviewTargets.Store(primary, reviewTargetCooldown{until: time.Now().Add(-time.Second), err: errors.New("review_upstream_status_503")})
	result, call, err := reviewAttempt(ctx, e.callReview, primary, "rules", Content{Coverage: Coverage{Complete: true}}, call.Correction)
	require.NoError(t, err)
	assert.Equal(t, "safe", result.Verdict)
	assert.True(t, call.UsageKnown)
	assert.Equal(t, 3, calls)
}
