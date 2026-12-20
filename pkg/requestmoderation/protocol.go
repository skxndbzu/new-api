package requestmoderation

import (
	"slices"
	"strings"

	"github.com/tidwall/gjson"
)

// addData is only for protocol fields whose entire value is model-visible data
// (arguments, results, schemas). Never call it on an unknown protocol envelope.
// JSON arguments stay inert text; neither parsing nor review executes tools.
func (c *Content) addData(role string, value gjson.Result, limit int) {
	if !value.Exists() || value.Type == gjson.Null {
		c.partial("missing_content_data")
		return
	}
	if value.Type == gjson.String {
		c.addText(role, value.String(), limit)
	} else {
		c.addText(role, value.Raw, limit)
	}
}

// Responses variants are taken from relaykit's input converters and hosted
// history registry. IDs/status/signatures are protocol metadata; payloads are
// explicit below. New envelope fields are gaps, not arbitrarily concatenated.
func (c *Content) addResponsesItem(item gjson.Result, ids map[string]bool, limit int) {
	if !item.IsObject() {
		c.partial("unsupported_input")
		return
	}
	if c.addAttachment("user", item) {
		return
	}
	kind := item.Get("type").String()
	fields := []string{}
	required := ""
	role := "tool"
	switch kind {
	case "", "message":
		role = item.Get("role").String()
		if role == "" {
			c.partial("unknown_role")
		}
		if !item.Get("content").Exists() || item.Get("content").Type == gjson.Null {
			c.partial("missing_message_content")
		}
		c.addParts(role, item.Get("content"), limit)
		fields = []string{"content"}
	case "function_call":
		fields, required, role = []string{"name", "arguments"}, "arguments", "assistant"
	case "custom_tool_call":
		fields, required, role = []string{"name", "input"}, "input", "assistant"
	case "function_call_output", "custom_tool_call_output", "computer_call_output":
		fields = []string{"output", "acknowledged_safety_checks"}
		output := item.Get("output")
		if output.IsArray() {
			c.addParts("tool", output, limit)
		} else if kind == "computer_call_output" && output.IsObject() {
			if output.Get("type").String() == "computer_screenshot" {
				// Native screenshot history uses the same image source contract.
				image := gjson.Parse(encode(map[string]any{"type": "input_image", "image_url": output.Get("image_url").String()}))
				c.addAttachment("tool", image)
			} else if !c.addAttachment("tool", output) {
				c.partial("unsupported_tool_output")
			}
		} else {
			c.addData("tool", output, limit)
		}
	case "reasoning":
		fields = []string{"summary", "content", "encrypted_content"}
		for _, field := range []string{"summary", "content"} {
			if value := item.Get(field); value.Exists() {
				c.addParts("assistant", value, limit)
			}
		}
		if item.Get("encrypted_content").String() != "" {
			c.partial("unreadable_reasoning")
		}
	case "compaction":
		fields = []string{"encrypted_content"}
		c.partial("unresolved_history")
	case "item_reference":
		if !ids[item.Get("id").String()] {
			c.partial("unresolved_reference")
		}
	case "web_search_call":
		fields = []string{"action", "sources", "results"}
	case "file_search_call":
		fields, required = []string{"queries", "results"}, "queries"
	case "code_interpreter_call":
		fields, required = []string{"code", "outputs"}, "code"
		if outputs := item.Get("outputs"); outputs.IsArray() {
			outputs.ForEach(func(_, output gjson.Result) bool {
				switch output.Get("type").String() {
				case "logs":
					c.addData("tool", output.Get("logs"), limit)
				case "image":
					image := gjson.Parse(encode(map[string]any{"type": "input_image", "image_url": output.Get("url").String()}))
					c.addAttachment("tool", image)
				default:
					c.partial("unsupported_tool_output")
				}
				return true
			})
		} else if outputs.Exists() && outputs.Type != gjson.Null {
			c.partial("unsupported_tool_output")
		}
	case "computer_call", "local_shell_call":
		fields, required = []string{"action", "pending_safety_checks"}, "action"
	case "local_shell_call_output", "apply_patch_call_output":
		fields, required = []string{"output"}, "output"
	case "apply_patch_call":
		fields, required = []string{"operation"}, "operation"
	case "mcp_call":
		fields, required = []string{"name", "arguments", "output", "error"}, "arguments"
	case "mcp_approval_request":
		fields, required = []string{"name", "arguments"}, "arguments"
	case "mcp_approval_response":
		fields = []string{"approve", "reason"}
	case "mcp_list_tools":
		fields, required = []string{"tools", "error"}, "tools"
	case "image_generation_call":
		fields = []string{"result", "revised_prompt", "size", "quality", "output_format", "background"}
		if value := item.Get("revised_prompt"); value.Exists() {
			c.addData("assistant", value, limit)
		}
		// This history item contains provider-generated binary data rather
		// than an input attachment with a validated media type.
		c.partial("attachment_unavailable")
	default:
		c.partial("unsupported_input")
		return
	}
	if required != "" && (!item.Get(required).Exists() || item.Get(required).Type == gjson.Null) {
		c.partial("missing_tool_payload")
	}
	if !slices.Contains([]string{"", "message", "reasoning", "compaction", "item_reference", "image_generation_call"}, kind) {
		for _, field := range fields {
			if kind == "code_interpreter_call" && field == "outputs" {
				continue
			}
			if field == "output" && slices.Contains([]string{"function_call_output", "custom_tool_call_output", "computer_call_output"}, kind) {
				continue
			}
			if value := item.Get(field); value.Exists() && value.Type != gjson.Null {
				c.addData(role, value, limit)
			}
		}
	}
	item.ForEach(func(key, _ gjson.Result) bool {
		if !slices.Contains(fields, key.String()) && !slices.Contains([]string{"type", "id", "role", "status", "call_id", "namespace", "server_label", "container_id", "approval_request_id"}, key.String()) {
			c.partial("unknown_input_field")
		}
		return true
	})
}

func (c *Content) addToolDefinition(tool gjson.Result, limit int) {
	if !tool.IsObject() {
		c.partial("unsupported_tool_definition")
		return
	}
	kind := tool.Get("type").String()
	// Function/custom schemas and Claude tools are wholly model-visible
	// definitions, including property descriptions, defaults and enum values.
	if slices.Contains([]string{"function", "custom"}, kind) || kind == "" && (tool.Get("input_schema").Exists() || tool.Get("functionDeclarations").Exists()) {
		c.addData("tool_description", tool, limit)
		return
	}
	if slices.Contains([]string{"web_search", "web_search_preview", "file_search", "code_interpreter", "computer", "computer_use_preview", "local_shell", "shell", "apply_patch", "mcp", "image_generation", "namespace"}, kind) || strings.HasPrefix(kind, "web_search_20") {
		// These definitions can contain URLs, instructions, tool lists and
		// schemas; they are data, not opaque protocol bookkeeping.
		c.addData("tool_description", tool, limit)
		return
	}
	c.partial("unsupported_tool_definition")
}
