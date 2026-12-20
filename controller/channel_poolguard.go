package controller

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

var channelGuardOperationPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func PoolGuardControl(c *gin.Context) {
	var req struct {
		ChannelID              int    `json:"channelId"`
		OperationID            string `json:"operationId"`
		Action                 string `json:"action"`
		ExpectedControlVersion string `json:"expectedControlVersion"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if c.ShouldBindJSON(&req) != nil || req.ChannelID <= 0 || !channelGuardOperationPattern.MatchString(req.OperationID) || !slices.Contains([]string{"inspect", "disable", "restore"}, req.Action) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid PoolGuard control request"})
		return
	}
	version, err := strconv.ParseInt(req.ExpectedControlVersion, 10, 64)
	if req.Action == "disable" && (err != nil || version < 0) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid control version"})
		return
	}
	state, err := model.ControlChannelGuard(req.ChannelID, req.OperationID, req.Action, version)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, model.ErrChannelGuardConflict) {
			status = http.StatusConflict
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"success": false, "message": "Channel control failed or ownership changed"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": state})
}

func PoolGuardProbe(c *gin.Context) {
	var req struct {
		ChannelID    int    `json:"channelId"`
		Model        string `json:"model"`
		Prompt       string `json:"prompt"`
		EndpointType string `json:"endpointType"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
	if c.ShouldBindJSON(&req) != nil || req.ChannelID <= 0 || len(req.Model) > 200 || strings.TrimSpace(req.Model) == "" || strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > 64<<10 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid PoolGuard probe request"})
		return
	}
	channel, err := model.GetChannelById(req.ChannelID, true)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Channel not found"})
		return
	}
	if !slices.Contains(channel.GetModels(), req.Model) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Model is not configured on this channel"})
		return
	}
	endpoint := req.EndpointType
	if endpoint == "" || endpoint == "auto" {
		endpoint = string(constant.EndpointTypeOpenAI)
		if channel.Type == constant.ChannelTypeCodex || strings.Contains(strings.ToLower(req.Model), "codex") {
			endpoint = string(constant.EndpointTypeOpenAIResponse)
		}
	}
	if endpoint != string(constant.EndpointTypeOpenAI) && endpoint != string(constant.EndpointTypeOpenAIResponse) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "PoolGuard supports text chat and responses endpoints"})
		return
	}
	userID := c.GetInt("id")
	if userID <= 0 {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	result := testChannelWithPrompt(ctx, channel, userID, req.Model, endpoint, channel.Type == constant.ChannelTypeCodex, req.Prompt)
	if result.localErr != nil || result.newAPIError != nil {
		// Upstream errors may contain credentials or provider internals.
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "PoolGuard upstream probe failed"})
		return
	}
	text, completed := poolGuardAnswer(result.responseBody)
	if !completed || strings.TrimSpace(text) == "" {
		c.JSON(http.StatusBadGateway, gin.H{"success": false, "message": "PoolGuard probe did not complete a text answer"})
		return
	}
	current, err := model.GetChannelById(req.ChannelID, false)
	if err != nil || current.ControlVersion != channel.ControlVersion {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "Channel changed during probe"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"channelId": req.ChannelID, "model": req.Model, "text": text, "completed": true, "controlVersion": strconv.FormatInt(channel.ControlVersion, 10)}})
}

// Only a completed text answer is gradable. Truncation, refusals, tool calls,
// failed events and a bare SSE [DONE] must never be interpreted as low quality.
func poolGuardAnswer(body []byte) (string, bool) {
	if gjson.ValidBytes(body) {
		root := gjson.ParseBytes(body)
		if root.Get("error").Exists() && root.Get("error").Type != gjson.Null {
			return "", false
		}
		if root.Get("choices").IsArray() {
			choice := root.Get("choices.0")
			if choice.Get("finish_reason").String() != "stop" || choice.Get("message.refusal").String() != "" || len(choice.Get("message.tool_calls").Array()) > 0 {
				return "", false
			}
			return choice.Get("message.content").String(), choice.Get("message.content").Type == gjson.String
		}
		if root.Get("status").String() != "completed" {
			return "", false
		}
		var answer strings.Builder
		for _, output := range root.Get("output").Array() {
			if output.Get("type").String() == "reasoning" {
				continue
			}
			if output.Get("type").String() != "message" || output.Get("status").String() != "completed" {
				return "", false
			}
			for _, part := range output.Get("content").Array() {
				if part.Get("type").String() != "output_text" {
					return "", false
				}
				answer.WriteString(part.Get("text").String())
			}
		}
		return answer.String(), answer.Len() > 0
	}
	var answer strings.Builder
	completed := false
	for line := range bytes.SplitSeq(body, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if !bytes.HasPrefix(line, []byte("data:")) {
			continue
		}
		payload := bytes.TrimSpace(bytes.TrimPrefix(line, []byte("data:")))
		if bytes.Equal(payload, []byte("[DONE]")) {
			continue
		}
		if !gjson.ValidBytes(payload) {
			return "", false
		}
		event := gjson.ParseBytes(payload)
		if event.Get("error").Exists() || slices.Contains([]string{"error", "response.failed", "response.incomplete"}, event.Get("type").String()) {
			return "", false
		}
		if event.Get("type").String() == "response.completed" {
			text, ok := poolGuardAnswer([]byte(event.Get("response").Raw))
			if !ok {
				return "", false
			}
			answer.Reset()
			answer.WriteString(text)
			completed = true
		}
		for _, choice := range event.Get("choices").Array() {
			if choice.Get("index").Int() != 0 {
				continue
			}
			if choice.Get("delta.refusal").String() != "" || len(choice.Get("delta.tool_calls").Array()) > 0 {
				return "", false
			}
			answer.WriteString(choice.Get("delta.content").String())
			if reason := choice.Get("finish_reason").String(); reason != "" {
				if reason != "stop" {
					return "", false
				}
				completed = true
			}
		}
	}
	return answer.String(), completed && answer.Len() > 0
}
