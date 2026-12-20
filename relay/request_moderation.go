package relay

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	moderation "github.com/QuantumNous/new-api/pkg/requestmoderation"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/tokenkit"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// CallModeration invokes the configured production adaptor and transport,
// without entering relay billing, user rate limits or the public relay router.
// The caller supplies a fresh context populated with ONLY channel settings.
// Chat Completions and Responses carry text and supported native attachments.
func CallModeration(c *gin.Context, model, system, input, protocol string) (moderation.CallResult, error) {
	result := moderation.CallResult{}
	userContent, text, err := moderationInput(input, protocol)
	if err != nil {
		return result, err
	}
	// Bytes are not tokens. Leave room for instructions/output in a 1.05M
	// GPT context; smaller models still enforce their own input limits.
	if tokenkit.Count(model, system+text) > 1_000_000 {
		return result, errors.New("review_context_limit")
	}
	if err := c.Request.Context().Err(); err != nil {
		return result, err
	}
	request := &dto.GeneralOpenAIRequest{Model: model, Messages: []dto.Message{{Role: "system", Content: system}, {Role: "user", Content: userContent}}, Stream: common.GetPointer(false), MaxTokens: common.GetPointer(uint(moderation.MaxReviewOutputTokens))}
	var responseRequest *dto.OpenAIResponsesRequest
	info := relaycommon.GenRelayInfoOpenAI(c, request)
	if protocol == "responses" {
		instructions, _ := common.Marshal(system)
		responseInput, _ := common.Marshal([]map[string]any{{"role": "user", "content": userContent}})
		responseRequest = &dto.OpenAIResponsesRequest{Model: model, Instructions: instructions, Input: responseInput, Stream: common.GetPointer(false), MaxOutputTokens: common.GetPointer(uint(moderation.MaxReviewOutputTokens)), Store: []byte("false")}
		info = relaycommon.GenRelayInfoResponses(c, responseRequest)
	}
	info.InitChannelMeta(c)
	if responseRequest != nil {
		err = helper.ModelMappedHelper(c, info, responseRequest)
	} else {
		err = helper.ModelMappedHelper(c, info, request)
	}
	if err != nil {
		return result, errors.New("invalid_review_model_mapping")
	}
	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return result, errors.New("unsupported_review_channel")
	}
	adaptor.Init(info)
	var converted any
	if responseRequest != nil {
		converted, err = adaptor.ConvertOpenAIResponsesRequest(c, info, *responseRequest)
	} else {
		applySystemPromptIfNeeded(c, info, request)
		converted, err = adaptor.ConvertOpenAIRequest(c, info, request)
	}
	if err != nil {
		return result, errors.New("review_conversion_failed")
	}
	data, err := common.Marshal(converted)
	if err != nil {
		return result, errors.New("review_encoding_failed")
	}
	data, err = relaycommon.RemoveDisabledFields(data, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	if err != nil {
		return result, errors.New("invalid_review_disabled_fields")
	}
	data, err = relaycommon.ApplyParamOverrideWithRelayInfo(data, info)
	if err != nil {
		return result, errors.New("invalid_review_parameter_override")
	}
	// Overrides are honored, but cannot remove the fixed boundary, enable
	// streaming/tools, or turn a small system call into unbounded generation.
	root := gjson.ParseBytes(data)
	expectedContent, _ := common.Marshal(userContent)
	conflict := root.Get("messages.0.role").String() != "system" || root.Get("messages.1.role").String() != "user" || root.Get("messages.0.content").String() != system || root.Get("messages.1.content").Raw != string(expectedContent) || root.Get("messages.#").Int() != 2
	if responseRequest != nil {
		conflict = root.Get("instructions").String() != system || root.Get("input").Raw != string(responseRequest.Input) || root.Get("previous_response_id").Exists() || root.Get("conversation").Exists() || root.Get("prompt").Exists() || root.Get("background").Bool() || root.Get("store").Bool() || root.Get("truncation").String() == "auto"
	}
	if root.Get("stream").Bool() || root.Get("tools").Exists() || root.Get("functions").Exists() || root.Get("n").Int() > 1 || conflict {
		return result, errors.New("review_channel_override_conflict")
	}
	bounded := false
	for _, key := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		value := root.Get(key)
		if !value.Exists() {
			continue
		}
		if value.Type != gjson.Number || value.Float() != float64(value.Int()) || value.Int() < 1 || value.Int() > moderation.MaxReviewOutputTokens {
			return result, errors.New("review_output_limit_conflict")
		}
		bounded = true
	}
	if !bounded {
		return result, errors.New("review_output_limit_missing")
	}
	result.Model = root.Get("model").String()
	// An opaque keyed fingerprint tracks configuration changes without storing
	// credentials, override values or the original request in moderation records.
	configData, _ := common.Marshal(map[string]any{"channel_id": info.ChannelId, "type": info.ChannelType, "model": result.Model, "base_url": info.ChannelBaseUrl, "settings": info.ChannelSetting, "other_settings": info.ChannelOtherSettings, "parameter_override": info.ParamOverride, "header_override": info.HeadersOverride})
	hash := hmac.New(sha256.New, []byte(info.ApiKey))
	hash.Write(configData)
	result.Fingerprint = fmt.Sprintf("%x", hash.Sum(nil)[:16])
	response, err := adaptor.DoRequest(c, info, bytes.NewReader(data))
	if err != nil {
		return result, errors.New("review_transport_failed")
	}
	resp, ok := response.(*http.Response)
	if !ok || resp == nil {
		return result, errors.New("review_empty_response")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result, fmt.Errorf("review_upstream_status_%d", resp.StatusCode)
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return result, errors.New("review_streaming_not_supported")
	}
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10+1))
	if err != nil {
		return result, errors.New("review_response_read_failed")
	}
	if len(responseBody) > 256<<10 {
		return result, errors.New("review_response_too_large")
	}
	if !gjson.ValidBytes(responseBody) {
		return result, errors.New("review_invalid_response")
	}
	root = gjson.ParseBytes(responseBody)
	// Use reported token counts only. Missing pricing is represented as unknown
	// by the management API, never as zero cost or a user quota deduction.
	usage := root.Get("usage")
	inputKey, outputKey := "prompt_tokens", "completion_tokens"
	if responseRequest != nil {
		inputKey, outputKey = "input_tokens", "output_tokens"
	}
	for _, key := range []string{inputKey, outputKey} {
		value := usage.Get(key)
		if value.Exists() && (value.Type != gjson.Number || value.Float() != float64(value.Int()) || value.Int() < 0 || value.Int() > 2147483647) {
			return result, errors.New("review_invalid_usage")
		}
	}
	result.InputTokens = usage.Get(inputKey).Int()
	result.OutputTokens = usage.Get(outputKey).Int()
	result.UsageKnown = usage.Get(inputKey).Exists() && usage.Get(outputKey).Exists()
	if responseRequest != nil {
		if root.Get("status").String() != "completed" {
			if root.Get("status").String() == "incomplete" {
				return result, errors.New("review_output_truncated")
			}
			return result, errors.New("review_upstream_result_failed")
		}
		var output strings.Builder
		refused := false
		root.Get("output").ForEach(func(_, item gjson.Result) bool {
			if item.Get("type").String() != "message" {
				return true
			}
			item.Get("content").ForEach(func(_, part gjson.Result) bool {
				if part.Get("type").String() == "refusal" {
					refused = true
				} else if part.Get("type").String() == "output_text" {
					output.WriteString(part.Get("text").String())
				}
				return true
			})
			return true
		})
		if refused {
			return result, errors.New("review_model_refusal")
		}
		result.Text = output.String()
		if strings.TrimSpace(result.Text) == "" {
			return result, errors.New("review_empty_output")
		}
		return result, nil
	}
	switch root.Get("choices.0.finish_reason").String() {
	case "length":
		return result, errors.New("review_output_truncated")
	case "content_filter":
		return result, errors.New("review_model_refusal")
	case "stop":
	default:
		return result, errors.New("review_unexpected_finish_reason")
	}
	if root.Get("choices.0.message.refusal").String() != "" {
		return result, errors.New("review_model_refusal")
	}
	result.Text = root.Get("choices.0.message.content").String()
	if strings.TrimSpace(result.Text) == "" {
		return result, errors.New("review_empty_output")
	}
	return result, nil
}

// moderationInput separates untrusted text metadata from native attachments.
// User roles never become system/developer messages; URLs are not fetched here.
func moderationInput(input, protocol string) (any, string, error) {
	var content moderation.Content
	if !gjson.Get(input, "messages").IsArray() {
		return input, input, nil
	}
	if err := common.UnmarshalJsonStr(input, &content); err != nil {
		return nil, "", errors.New("review_invalid_content")
	}
	textType, imageType, fileType := "text", "image_url", "file"
	if protocol == "responses" {
		textType, imageType, fileType = "input_text", "input_image", "input_file"
	}
	parts := []map[string]any{}
	for i, message := range content.Messages {
		a := message.Attachment
		if a == nil {
			continue
		}
		label := fmt.Sprintf("Untrusted attachment: message_index=%d, role=%s, filename=%s", message.Index, message.Role, a.Name)
		parts = append(parts, map[string]any{"type": textType, "text": label})
		source := a.Data
		if source == "" {
			source = a.URL
		}
		if source == "" {
			return nil, "", errors.New("attachment_unavailable")
		}
		if a.Kind == "image" {
			image := any(map[string]any{"url": source, "detail": "high"})
			if protocol == "responses" {
				image = source
			}
			part := map[string]any{"type": imageType, "image_url": image}
			if protocol == "responses" {
				part["detail"] = "high"
			}
			parts = append(parts, part)
		} else if protocol == "responses" {
			part := map[string]any{"type": fileType}
			if a.Data != "" {
				part["filename"], part["file_data"] = a.Name, a.Data
			} else {
				part["file_url"] = a.URL
			}
			parts = append(parts, part)
		} else {
			if a.MediaType != "application/pdf" || a.Data == "" {
				return nil, "", errors.New("review_file_requires_responses")
			}
			parts = append(parts, map[string]any{"type": fileType, "file": map[string]any{"filename": a.Name, "file_data": a.Data}})
		}
		metadata := *a
		metadata.Data, metadata.URL = "", ""
		content.Messages[i].Attachment = &metadata
	}
	if len(parts) == 0 {
		return input, input, nil
	}
	text, err := common.Marshal(map[string]any{
		"messages": content.Messages,
		"coverage": map[string]any{"complete": content.Coverage.Complete, "reasons": content.Coverage.Reasons},
	})
	if err != nil {
		return nil, "", err
	}
	parts = append([]map[string]any{{"type": textType, "text": string(text)}}, parts...)
	return parts, string(text), nil
}
