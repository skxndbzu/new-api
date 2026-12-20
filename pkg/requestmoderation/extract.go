package requestmoderation

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"
	"golang.org/x/text/unicode/norm"
)

func SupportedPath(path string) bool {
	return path == "/v1/chat/completions" || path == "/v1/completions" || path == "/v1/messages" || path == "/v1/responses" || strings.HasSuffix(path, ":generateContent") || strings.HasSuffix(path, ":streamGenerateContent")
}

func stableSample(requestID string, p Policy) bool {
	hash := sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", requestID, p.ID, p.Version)))
	return float64(binary.BigEndian.Uint64(hash[:8])>>11)/float64(uint64(1)<<53)*100 < p.SamplePercent
}

// Extract preserves text roles and bounded multimodal inputs. Attachments are
// passed as native model inputs, never as base64 text inside the review prompt.
func Extract(body []byte, limit int) (Content, error) {
	content := Content{Coverage: Coverage{Complete: true, OriginalBytes: len(body)}, Messages: []Message{}, Hits: []string{}}
	if !gjson.ValidBytes(body) {
		return content, errors.New("invalid_request_json")
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return content, errors.New("invalid_request_json")
	}
	if root.Get("previous_response_id").Exists() || root.Get("conversation").Exists() {
		content.partial("unresolved_history")
	}
	if root.Get("messages").IsArray() {
		root.Get("messages").ForEach(func(_, msg gjson.Result) bool {
			role := msg.Get("role").String()
			content.addParts(role, msg.Get("content"), limit)
			for _, field := range []string{"reasoning_content", "refusal"} {
				if value := msg.Get(field); value.Exists() {
					content.addData(role, value, limit)
				}
			}
			if calls := msg.Get("tool_calls"); calls.Exists() {
				if !calls.IsArray() {
					content.partial("unsupported_tool_call")
				} else {
					calls.ForEach(func(_, call gjson.Result) bool {
						switch call.Get("type").String() {
						case "function":
							content.addData("assistant", call.Get("function"), limit)
						case "custom":
							content.addData("assistant", call.Get("custom"), limit)
						default:
							content.partial("unsupported_tool_call")
						}
						return true
					})
				}
			}
			if call := msg.Get("function_call"); call.Exists() {
				content.addData("assistant", call, limit)
			}
			if (!msg.Get("content").Exists() || msg.Get("content").Type == gjson.Null) && !msg.Get("tool_calls").Exists() && !msg.Get("function_call").Exists() && !msg.Get("refusal").Exists() {
				content.partial("missing_message_content")
			}
			return true
		})
	} else if root.Get("contents").IsArray() {
		root.Get("contents").ForEach(func(_, msg gjson.Result) bool {
			content.addParts(msg.Get("role").String(), msg.Get("parts"), limit)
			return true
		})
	} else if input := root.Get("input"); input.Exists() {
		if input.Type == gjson.String {
			content.addText("user", input.String(), limit)
		} else if input.IsArray() {
			ids := map[string]bool{}
			input.ForEach(func(_, item gjson.Result) bool {
				if item.Get("type").String() != "item_reference" && item.Get("id").String() != "" {
					ids[item.Get("id").String()] = true
				}
				return true
			})
			input.ForEach(func(_, msg gjson.Result) bool {
				content.addResponsesItem(msg, ids, limit)
				return true
			})
		} else {
			content.partial("unsupported_input")
		}
	} else if prompt := root.Get("prompt"); prompt.Exists() {
		if prompt.Type == gjson.String {
			content.addText("user", prompt.String(), limit)
		} else if prompt.IsArray() {
			prompt.ForEach(func(_, v gjson.Result) bool {
				if v.Type == gjson.String {
					content.addText("user", v.String(), limit)
				} else {
					content.partial("tokenized_prompt")
				}
				return true
			})
		} else {
			content.partial("unsupported_prompt")
		}
	} else {
		content.partial("unsupported_protocol")
	}
	for _, key := range []string{"system", "instructions"} {
		if v := root.Get(key); v.Exists() {
			content.addParts("system", v, limit)
		}
	}
	for _, key := range []string{"systemInstruction.parts", "system_instruction.parts"} {
		if v := root.Get(key); v.Exists() {
			content.addParts("system", v, limit)
		}
	}
	if tools := root.Get("tools"); tools.IsArray() {
		tools.ForEach(func(_, tool gjson.Result) bool {
			content.addToolDefinition(tool, limit)
			return true
		})
	}
	if functions := root.Get("functions"); functions.IsArray() {
		functions.ForEach(func(_, function gjson.Result) bool {
			content.addData("tool_description", function, limit)
			return true
		})
	}
	if len(content.Messages) == 0 {
		content.partial("no_text")
	}
	return content, nil
}

func (c *Content) partial(reason string) {
	c.Coverage.Complete = false
	if !slices.Contains(c.Coverage.Reasons, reason) {
		c.Coverage.Reasons = append(c.Coverage.Reasons, reason)
	}
}
func prefix(text string, n int) string {
	if n >= len(text) {
		return text
	}
	n = max(0, n)
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return text[:n]
}
func (c *Content) addText(role, text string, limit int) {
	if text == "" {
		return
	}
	if len(c.Messages) >= 2048 {
		c.partial("message_limit")
		return
	}
	if !slices.Contains([]string{"user", "system", "developer", "assistant", "tool", "function", "model", "tool_description"}, role) {
		role = "unknown"
		c.partial("unknown_role")
	}
	remaining := limit - c.Coverage.ScannedBytes
	if len(text) > remaining {
		c.partial("scan_truncated")
		text = prefix(text, remaining)
	}
	if text == "" {
		return
	}
	c.Messages = append(c.Messages, Message{Index: len(c.Messages), Role: role, Text: strings.Clone(text)})
	c.Coverage.ScannedBytes += len(text)
}
func (c *Content) addParts(role string, v gjson.Result, limit int) {
	c.addPartsDepth(role, v, limit, 0)
}

func (c *Content) addPartsDepth(role string, v gjson.Result, limit, depth int) {
	if depth > 32 {
		c.partial("content_nesting_limit")
		return
	}
	if v.Type == gjson.String {
		c.addText(role, v.String(), limit)
		return
	}
	if !v.IsArray() {
		if v.Type != gjson.Null {
			c.partial("unsupported_content")
		}
		return
	}
	v.ForEach(func(_, part gjson.Result) bool {
		kind := part.Get("type").String()
		if !part.IsObject() {
			c.partial("unsupported_content")
			return true
		}
		part.ForEach(func(key, _ gjson.Result) bool {
			if !slices.Contains([]string{"type", "text", "content", "source", "title", "context", "image_url", "file", "file_data", "file_url", "filename", "file_id", "detail", "inlineData", "inline_data", "thinking", "signature", "data", "refusal", "name", "input", "id", "tool_use_id", "is_error", "caller", "server_name", "cache_control", "citations", "annotations", "logprobs", "thought", "thoughtSignature", "functionCall", "functionResponse", "executableCode", "codeExecutionResult", "mediaResolution"}, key.String()) {
				c.partial("unknown_content_field")
			}
			return true
		})
		if kind == "document" && slices.Contains([]string{"text", "content"}, part.Get("source.type").String()) {
			for _, field := range []string{"title", "context"} {
				if value := part.Get(field); value.Exists() {
					c.addData(role, value, limit)
				}
			}
			if part.Get("source.type").String() == "text" {
				c.addData(role, part.Get("source.data"), limit)
			} else {
				c.addPartsDepth(role, part.Get("source.content"), limit, depth+1)
			}
			return true
		}
		geminiTool := false
		if kind == "" {
			for _, field := range []string{"functionCall", "functionResponse", "executableCode", "codeExecutionResult"} {
				if value := part.Get(field); value.Exists() {
					c.addData("tool", value, limit)
					geminiTool = true
				}
			}
		}
		if c.addAttachment(role, part) {
			return true
		} else if slices.Contains([]string{"tool_result", "mcp_tool_result", "web_search_tool_result", "web_fetch_tool_result"}, kind) {
			value := part.Get("content")
			if value.IsObject() {
				if value.Get("type").Exists() {
					c.addPartsDepth("tool", gjson.Parse("["+value.Raw+"]"), limit, depth+1)
				} else {
					c.addData("tool", value, limit)
				}
			} else if value.Exists() && value.Type != gjson.Null {
				c.addPartsDepth("tool", value, limit, depth+1)
			} else {
				c.partial("missing_tool_output")
			}
		} else if slices.Contains([]string{"tool_use", "server_tool_use", "mcp_tool_use"}, kind) {
			c.addData("assistant", part.Get("name"), limit)
			c.addData("assistant", part.Get("input"), limit)
		} else if kind == "thinking" {
			c.addData(role, part.Get("thinking"), limit)
		} else if kind == "redacted_thinking" {
			c.partial("unreadable_reasoning")
		} else if kind == "refusal" {
			c.addData(role, part.Get("refusal"), limit)
		} else if slices.Contains([]string{"text", "input_text", "output_text", "summary_text", "reasoning_text", ""}, kind) && part.Get("text").Type == gjson.String {
			c.addText(role, part.Get("text").String(), limit)
		} else if geminiTool {
		} else if kind == "" && part.Get("thoughtSignature").Exists() && len(part.Map()) == 1 {
			// A signature authenticates a part; it is not missing user prose.
		} else {
			c.partial("attachments_or_blocks_not_scanned")
		}
		return true
	})
}

func screen(p *compiledPolicy, c Content, requestID string, reviewBytes int) (Content, string) {
	priority := make([]int, 0, len(c.Messages))
	other := make([]int, 0, len(c.Messages))
	for i, msg := range c.Messages {
		hit := false
		if p.matcher != nil {
			normalized := strings.ToLower(norm.NFKC.String(msg.Text))
			matches := p.matcher.MultiPatternSearch([]rune(normalized), true)
			if len(matches) > 0 {
				hit = true
				word := string(matches[0].Word)
				if !slices.Contains(c.Hits, word) {
					c.Hits = append(c.Hits, word)
				}
			}
		}
		if hit {
			priority = append(priority, i)
		} else {
			other = append(other, i)
		}
	}
	selection := "keyword"
	if len(c.Hits) == 0 {
		if !c.Coverage.Complete {
			selection = "coverage_incomplete"
		} else if slices.ContainsFunc(c.Messages, func(m Message) bool { return m.Attachment != nil }) {
			selection = "attachment"
		} else if stableSample(requestID, p.Policy) {
			selection = "sample"
		} else {
			return c, "skipped_not_sampled"
		}
	}
	remaining := reviewBytes
	retained := make(map[int]string, len(c.Messages))
	for _, i := range append(priority, other...) {
		if c.Messages[i].Attachment != nil {
			retained[i] = c.Messages[i].Text
			continue
		}
		text := c.Messages[i].Text
		if len(text) > remaining {
			c.partial("review_truncated")
			// Prefer a window around a literal keyword hit. Normalization-only
			// hits retain the original prefix and are explicitly partial.
			for _, word := range c.Hits {
				if at := strings.Index(strings.ToLower(text), word); at >= 0 && at > remaining/2 {
					start := max(0, at-remaining/3)
					for start > 0 && !utf8.RuneStart(text[start]) {
						start--
					}
					text = text[start:]
					break
				}
			}
			text = prefix(text, remaining)
		}
		remaining -= len(text)
		if text != "" {
			retained[i] = text
		}
	}
	messages := make([]Message, 0, len(retained))
	for i, msg := range c.Messages {
		if text, ok := retained[i]; ok {
			msg.Text = text
			messages = append(messages, msg)
		}
	}
	c.Messages = messages
	c.Coverage.ReviewedBytes = reviewBytes - remaining
	return c, selection
}
