package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// A team grant covers inference with client-provided history. It does not
// authorize reading the host's stored responses, files or hosted tools.
// Validate on both hops. Keep the original body intact for local fallback.
func sharedResponses(body map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(body)+1)
	for k, raw := range body {
		switch k {
		case "model", "instructions", "stream", "stream_options", "reasoning",
			"include", "max_output_tokens", "parallel_tool_calls", "temperature",
			"top_p", "top_logprobs", "truncation", "prompt_cache_key", "prompt_cache_retention",
			"metadata", "safety_identifier", "user", "service_tier", "max_tool_calls":
		case "store", "background":
			if string(raw) != "false" && string(raw) != "null" {
				return nil, errors.New("shared OpenAI requests require store=false and no background execution")
			}
		case "previous_response_id", "conversation", "prompt":
			if string(raw) != "null" {
				return nil, errors.New("send full history including reasoning and tool results on shared OpenAI requests")
			}
		case "input", "tools", "tool_choice", "text":
			// Forward exactly the structure we checked, including when a
			// nested object contained duplicate keys. Preserve JSON numbers.
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			if decoder.Decode(&value) != nil {
				return nil, errors.New("invalid shared Responses field")
			}
			switch k {
			case "input":
				if err := checkResponseInput(value); err != nil {
					return nil, err
				}
			case "tools":
				for _, tool := range array(value) {
					if !clientTool(object(tool), true) {
						return nil, errors.New("shared Responses supports client functions and custom tools only")
					}
				}
			case "tool_choice":
				if choice := object(value); choice != nil && !clientTool(choice, false) {
					return nil, errors.New("unsupported shared tool choice")
				}
			case "text":
				if !localSchemaRefs(value) {
					return nil, errors.New("text format requires local schema references")
				}
			}
			var err error
			raw, err = json.Marshal(value)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unsupported field on a shared OpenAI resource: %s", k)
		}
		out[k] = raw
	}
	out["store"] = json.RawMessage("false")
	return out, nil
}

func clientTool(tool fields, definition bool) bool {
	switch tool["type"] {
	case "function", "custom":
		return str(tool["name"]) != "" && localSchemaRefs(tool["parameters"])
	case "namespace", "allowed_tools":
		if definition != (tool["type"] == "namespace") {
			return false
		}
		for _, nested := range array(tool["tools"]) {
			fn := object(nested)
			if (fn["type"] != "function" && fn["type"] != "custom") || !clientTool(fn, definition) {
				return false
			}
		}
		return true
	}
	return false
}

func checkResponseInput(value any) error {
	if _, ok := value.(string); ok {
		return nil
	}
	items, ok := value.([]any)
	if !ok {
		return errors.New("shared Responses input must be text or a list of items")
	}
	for _, v := range items {
		item := object(v)
		var content any
		switch item["type"] {
		case "message", nil:
			if str(item["role"]) == "" {
				return errors.New("shared messages require a role")
			}
			content = item["content"]
		case "function_call_output", "custom_tool_call_output":
			content = item["output"]
		case "reasoning", "function_call", "custom_tool_call", "compaction":
			// These are self-contained output items. Keep IDs, encrypted
			// reasoning, summaries, arguments and call IDs in their original order.
			continue
		default:
			return errors.New("unsupported shared Responses item, send self-contained history")
		}
		if _, ok := content.(string); ok {
			continue
		}
		parts, ok := content.([]any)
		if !ok {
			return errors.New("expected text or a list of content parts")
		}
		for _, part := range parts {
			p := object(part)
			switch p["type"] {
			case "input_text", "output_text", "refusal", "tool_reference":
			case "input_image":
				if p["file_id"] != nil || !imageSource(str(p["image_url"])) {
					return errors.New("shared images require an HTTP(S) image URL or base64 image data URL")
				}
			default:
				return errors.New("unsupported shared Responses content part")
			}
		}
	}
	return nil
}
