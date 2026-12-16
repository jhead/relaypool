package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// A remote image URL may cause the backend to fetch it. Only fixed
// hosted provider destinations may receive these parts on shared routes.
type chatRules struct {
	allowImages bool
	hasImage    bool
}

func validateSharedChat(b map[string]json.RawMessage) error {
	return new(chatRules).validate(b)
}
func (rules *chatRules) validate(b map[string]json.RawMessage) error {
	for k := range b {
		switch k {
		case "model", "messages", "stream", "max_tokens", "max_completion_tokens", "temperature", "top_p", "stop", "seed", "presence_penalty", "frequency_penalty", "stream_options":
		case "reasoning_effort":
			if !slices.Contains([]string{"none", "minimal", "low", "medium", "high", "xhigh", "max"}, chatString(b[k])) {
				return errors.New("reasoning_effort must be none, minimal, low, medium, high, xhigh or max")
			}
		case "tools":
			var tools []json.RawMessage
			if json.Unmarshal(b[k], &tools) != nil {
				return errors.New("tools must be a list of client functions")
			}
			for _, tool := range tools {
				if err := checkFunction(tool, "definition"); err != nil {
					return err
				}
			}
		case "tool_choice":
			if !slices.Contains([]string{"none", "auto", "required"}, chatString(b[k])) {
				if err := checkFunction(b[k], "choice"); err != nil {
					return err
				}
			}
		case "parallel_tool_calls":
			if string(b[k]) != "true" && string(b[k]) != "false" {
				return errors.New("parallel_tool_calls must be a boolean")
			}
		default:
			return fmt.Errorf("unsupported field on a shared resource: %s", k)
		}
	}
	var messages []json.RawMessage
	if json.Unmarshal(b["messages"], &messages) != nil || len(messages) == 0 {
		return errors.New("shared resources require chat messages")
	}
	for _, msg := range messages {
		if err := rules.checkChatMessage(msg); err != nil {
			return err
		}
	}
	return nil
}

// Only exact protocol field names are accepted. Using a map here avoids
// encoding/json's case-insensitive struct-field matching.
func chatObject(raw json.RawMessage, keys ...string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return nil, errors.New("expected a chat object")
	}
	for k := range obj {
		if !slices.Contains(keys, k) {
			return nil, fmt.Errorf("unsupported chat field: %s", k)
		}
	}
	return obj, nil
}

func chatString(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

func checkFunction(raw json.RawMessage, mode string) error {
	keys := []string{"type", "function"}
	fields := []string{"name"}
	switch mode {
	case "definition":
		fields = append(fields, "description", "parameters", "strict")
	case "call":
		keys = append(keys, "id")
		fields = append(fields, "arguments")
	}
	obj, err := chatObject(raw, keys...)
	if err != nil {
		return err
	}
	if chatString(obj["type"]) != "function" {
		return errors.New("shared resources support client-defined function tools only")
	}
	fn, err := chatObject(obj["function"], fields...)
	if err != nil {
		return err
	}
	if chatString(fn["name"]) == "" {
		return errors.New("tool function name is required")
	}
	if mode == "call" && (chatString(obj["id"]) == "" || !isChatString(fn["arguments"])) {
		return errors.New("tool calls require an id and string arguments")
	}
	if schema, ok := fn["parameters"]; ok {
		var root map[string]any
		d := json.NewDecoder(bytes.NewReader(schema))
		d.UseNumber()
		if d.Decode(&root) != nil || root == nil {
			return errors.New("tool parameters must be a JSON schema object")
		}
		if !localSchemaRefs(root) {
			return errors.New("tool parameters require local schema references")
		}
	}
	return nil
}

func localSchemaRefs(node any) bool {
	switch v := node.(type) {
	case map[string]any:
		for k, child := range v {
			if k == "$ref" || k == "$dynamicRef" || k == "$recursiveRef" {
				if ref, ok := child.(string); ok && ref != "" && !strings.HasPrefix(ref, "#") {
					return false
				}
			}
			if !localSchemaRefs(child) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !localSchemaRefs(child) {
				return false
			}
		}
	}
	return true
}

func isChatString(raw json.RawMessage) bool {
	return len(raw) > 0 && raw[0] == '"'
}

func (rules *chatRules) checkChatMessage(raw json.RawMessage) error {
	msg, err := chatObject(raw, "role", "content", "name", "tool_calls", "tool_call_id", "reasoning_content", "reasoning", "reasoning_details")
	if err != nil {
		return err
	}
	role := chatString(msg["role"])
	switch role {
	case "user", "system", "developer", "assistant", "tool":
	default:
		return errors.New("unsupported shared message role")
	}
	for _, key := range []string{"tool_calls", "reasoning_content", "reasoning", "reasoning_details"} {
		if msg[key] != nil && role != "assistant" {
			return fmt.Errorf("%s requires an assistant message", key)
		}
	}
	if role == "tool" && chatString(msg["tool_call_id"]) == "" {
		return errors.New("tool result requires tool_call_id")
	}
	if role != "tool" && msg["tool_call_id"] != nil {
		return errors.New("tool_call_id requires a tool result message")
	}
	var calls []json.RawMessage
	if arr := msg["tool_calls"]; arr != nil {
		if json.Unmarshal(arr, &calls) != nil {
			return errors.New("invalid assistant tool_calls")
		}
		for _, call := range calls {
			if err := checkFunction(call, "call"); err != nil {
				return err
			}
		}
	}
	content := msg["content"]
	if isChatString(content) || len(calls) > 0 && (content == nil || string(content) == "null") {
		return nil
	}
	var parts []json.RawMessage
	if json.Unmarshal(content, &parts) != nil || parts == nil {
		return errors.New("shared message content must be a string or content array")
	}
	for _, part := range parts {
		obj, err := chatObject(part, "type", "text", "image_url")
		if err != nil {
			return err
		}
		switch chatString(obj["type"]) {
		case "text":
			if !isChatString(obj["text"]) || obj["image_url"] != nil {
				return errors.New("invalid text part")
			}
		case "image_url":
			if !rules.allowImages {
				return errors.New("shared image input requires an OpenRouter or OpenAI resource")
			}
			img, err := chatObject(obj["image_url"], "url", "detail")
			if err != nil || obj["text"] != nil || !imageSource(chatString(img["url"])) {
				return errors.New("expected an HTTP(S) image URL or base64 image data URL")
			}
			rules.hasImage = true
		default:
			return errors.New("unsupported shared message content part")
		}
	}
	return nil
}

// Forward the reference as supplied. RelayPool never downloads images and
// leaves decoding, resolution, detail and model compatibility to the provider.
func imageSource(s string) bool {
	if len(s) >= 11 && strings.EqualFold(s[:11], "data:image/") {
		header, _, ok := strings.Cut(s, ",")
		return ok && strings.HasSuffix(strings.ToLower(header), ";base64")
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}
