package controller

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestPoolGuardLifecycle(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousRatios, previousCache := ratio_setting.ModelRatio2JSONString(), common.MemoryCacheEnabled
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(previousRatios))
		common.MemoryCacheEnabled = previousCache
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"gpt-4o-mini":0.1,"gpt-6-sol":1}`))
	db := setupModelListControllerTestDB(t)
	common.MemoryCacheEnabled = false
	require.NoError(t, db.AutoMigrate(&model.ChannelGuardReceipt{}, &model.Log{}, &model.AuditLog{}, &model.UserAccessToken{}, &model.CasbinRule{}, &model.AuthzRole{}, &model.Option{}))
	previousMaster := common.IsMasterNode
	common.IsMasterNode = true
	require.NoError(t, authz.Init(db))
	common.IsMasterNode = previousMaster
	service.InitHttpClient()
	root := model.User{Username: "poolguard-test", Role: common.RoleRootUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&root).Error)
	token := model.UserAccessToken{UserId: root.Id, Name: "integration-only", TokenHash: model.AccessTokenFingerprint("nap_poolguard-local-test")}
	require.NoError(t, token.SetScopes([]string{"channel:read", "channel:operate"}))
	require.NoError(t, db.Create(&token).Error)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.Contains(t, string(body), "2+2")
		assert.Equal(t, "Bearer mock-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/responses" {
			fmt.Fprint(w, `{"id":"resp_test","object":"response","model":"gpt-4o-mini","status":"completed","output":[{"type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"4"}]}],"usage":{"input_tokens":8,"output_tokens":1,"total_tokens":9}}`)
		} else {
			fmt.Fprint(w, `{"id":"chat-test","object":"chat.completion","model":"gpt-4o-mini","choices":[{"index":0,"message":{"role":"assistant","content":"4"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":1,"total_tokens":9}}`)
		}
	}))
	defer upstream.Close()
	base := upstream.URL
	channel := model.Channel{Name: "PoolGuard local mock", Type: 1, Key: "mock-key", BaseURL: &base, Models: "gpt-4o-mini", Group: "default", Status: 1}
	require.NoError(t, channel.Insert())
	router := gin.New()
	router.Use(gin.Recovery())
	for _, route := range []struct {
		method, path string
		permission   authz.Permission
		handler      gin.HandlerFunc
	}{
		{"POST", "/api/channel/poolguard/probe", authz.ChannelOperate, PoolGuardProbe},
		{"POST", "/api/channel/poolguard/control", authz.ChannelOperate, PoolGuardControl},
		{"GET", "/api/channel/", authz.ChannelRead, GetAllChannels},
		{"GET", "/api/channel/:id", authz.ChannelRead, GetChannel},
		{"POST", "/api/channel/:id/status", authz.ChannelOperate, UpdateChannelStatus},
	} {
		middleware.DeclareAccessTokenPermissionRoute(route.method, route.path, route.permission)
		router.Handle(route.method, route.path, middleware.AdminAuth(), middleware.RequirePermission(route.permission), route.handler)
	}
	call := func(path, body, credential string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/channel/poolguard/"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if credential != "" {
			r.Header.Set("Authorization", "Bearer "+credential)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	assert.Equal(t, 401, call("probe", `{}`, "").Code)
	assert.Equal(t, 401, call("probe", `{}`, "nap_invalid").Code)
	probe := fmt.Sprintf(`{"channelId":%d,"model":"gpt-4o-mini","prompt":"2+2?","endpointType":"openai"}`, channel.Id)
	w := call("probe", probe, "nap_poolguard-local-test")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Equal(t, "4", gjson.GetBytes(w.Body.Bytes(), "data.text").String())
	control := fmt.Sprintf(`{"channelId":%d,"operationId":"test-cycle","action":"disable","expectedControlVersion":"0"}`, channel.Id)
	w = call("control", control, "nap_poolguard-local-test")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Equal(t, "isolated", gjson.GetBytes(w.Body.Bytes(), "data.state").String())
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	clone := *stored
	clone.Id = 0
	clone.Name = "Copied isolated channel"
	require.NoError(t, clone.Insert())
	assert.Empty(t, clone.GuardOperation)
	assert.Zero(t, clone.ControlVersion)
	assert.Equal(t, 200, call("control", control, "nap_poolguard-local-test").Code)
	assert.False(t, model.UpdateChannelStatus(channel.Id, "mock-key", 1, ""), "native recovery must not override isolation")
	w = call("probe", strings.Replace(probe, `"openai"`, `"openai-response"`, 1), "nap_poolguard-local-test")
	require.Equal(t, 200, w.Code, w.Body.String())
	assert.Equal(t, "4", gjson.GetBytes(w.Body.Bytes(), "data.text").String())
	restore := fmt.Sprintf(`{"channelId":%d,"operationId":"test-cycle","action":"restore"}`, channel.Id)
	require.Equal(t, 200, call("control", restore, "nap_poolguard-local-test").Code)
	require.Equal(t, 200, call("control", restore, "nap_poolguard-local-test").Code)
	control = strings.ReplaceAll(strings.Replace(control, "test-cycle", "manual-cycle", 1), `"0"`, `"2"`)
	require.Equal(t, 200, call("control", control, "nap_poolguard-local-test").Code)
	require.True(t, model.UpdateChannelStatus(channel.Id, "", 2, "manual operation"))
	assert.Equal(t, 409, call("control", strings.ReplaceAll(restore, "test-cycle", "manual-cycle"), "nap_poolguard-local-test").Code)
	require.True(t, model.UpdateChannelStatus(channel.Id, "", 1, "manual operation"))
	// Optional actual Java adapter + local Go server integration. No production
	// databases or channels are used; an explicitly supplied upstream is optional.
	if marker := os.Getenv("POOLGUARD_INTEGRATION_FILE"); marker != "" {
		liveID := 0
		if config := os.Getenv("POOLGUARD_LIVE_CONFIG"); config != "" {
			body, err := os.ReadFile(config)
			require.NoError(t, err)
			var cfg struct{ Base, Key string }
			require.NoError(t, common.Unmarshal(body, &cfg))
			live := model.Channel{Name: "Authorized live test", Type: 1, Key: cfg.Key, BaseURL: &cfg.Base, Models: "gpt-6-sol", Group: "default", Status: 1}
			require.NoError(t, live.Insert())
			liveID = live.Id
		}
		server := httptest.NewServer(router)
		defer server.Close()
		payload, err := common.Marshal(map[string]any{"url": server.URL, "channelId": channel.Id, "liveChannelId": liveID})
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0700))
		require.NoError(t, os.WriteFile(marker, payload, 0600))
		require.Eventually(t, func() bool { _, err := os.Stat(marker + ".done"); return err == nil }, 4*time.Minute, 250*time.Millisecond)
	}
}

func TestPoolGuardRejectsIncompleteAnswers(t *testing.T) {
	for _, body := range []string{
		`{"choices":[{"message":{"content":"4"},"finish_reason":"length"}]}`,
		`{"choices":[{"message":{"content":"4","refusal":"no"},"finish_reason":"stop"}]}`,
		`{"status":"incomplete","output":[]}`,
		"data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"4\"}}]}\n\ndata: [DONE]\n",
	} {
		_, ok := poolGuardAnswer([]byte(body))
		assert.False(t, ok, body)
	}
	text, ok := poolGuardAnswer(bytes.TrimSpace([]byte("data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"4\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n")))
	assert.True(t, ok)
	assert.Equal(t, "4", text)
}
