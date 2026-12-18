package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Stateless adapters on the loopback listener. Dedicated OpenAI resources
// receive Responses in their original format, including over a team relay.
type fields = map[string]any

func str(v any) string         { s, _ := v.(string); return s }
func object(v any) fields      { o, _ := v.(fields); return o }
func array(v any) []any        { a, _ := v.([]any); return a }
func compactJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func selectFields(o fields, keys ...string) fields {
	out := fields{}
	for _, k := range keys {
		if v := o[k]; v != nil {
			out[k] = v
		}
	}
	return out
}

type chatInput struct {
	anthropic bool
	messages  []fields
	custom    map[string]bool
}

func (c *chatInput) message(role string, text any) {
	if role == "developer" {
		role = "system"
	}
	c.messages = append(c.messages, fields{"role": role, "content": text})
}
func (c *chatInput) toolCall(id, name, args string) {
	call := fields{"id": id, "type": "function", "function": fields{"name": name, "arguments": args}}
	if n := len(c.messages); n > 0 && c.messages[n-1]["role"] == "assistant" {
		last := c.messages[n-1]
		calls, _ := last["tool_calls"].([]fields)
		last["tool_calls"] = append(calls, call)
		return
	}
	c.messages = append(c.messages, fields{"role": "assistant", "content": nil, "tool_calls": []fields{call}})
}

// Preserve mixed content in its original order. Keep the existing string
// representation for clients and backends that exchange only text.
type contentParts []fields

func (parts contentParts) content() any {
	var texts []string
	for _, p := range parts {
		if p["type"] != "text" {
			return parts
		}
		texts = append(texts, str(p["text"]))
	}
	return strings.Join(texts, "\n")
}
func (parts *contentParts) add(p fields) error {
	var ref string
	switch p["type"] {
	case "text", "input_text", "output_text":
		*parts = append(*parts, fields{"type": "text", "text": str(p["text"])})
		return nil
	case "input_image":
		ref = str(p["image_url"])
	case "image":
		source := object(p["source"])
		switch source["type"] {
		case "url":
			ref = str(source["url"])
		case "base64":
			ref = "data:" + str(source["media_type"]) + ";base64," + str(source["data"])
		}
	default:
		return errors.New("unsupported content block")
	}
	if !imageSource(ref) {
		return errors.New("expected an HTTP(S) image URL or base64 image data URL")
	}
	image := fields{"url": ref}
	if detail := p["detail"]; detail != nil {
		image["detail"] = detail
	}
	*parts = append(*parts, fields{"type": "image_url", "image_url": image})
	return nil
}

func toolContent(v any) (any, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	var parts contentParts
	for _, block := range array(v) {
		p := object(block)
		if p["type"] == "tool_reference" {
			p = fields{"type": "text", "text": p["tool_name"]}
		}
		if err := parts.add(p); err != nil {
			return nil, err
		}
	}
	return parts.content(), nil
}

func (c *chatInput) history(item fields) error {
	switch item["type"] {
	case "reasoning":
		return nil
	case "function_call", "custom_tool_call":
		args := str(item["arguments"])
		if item["type"] == "custom_tool_call" {
			args = compactJSON(fields{"input": item["input"]})
		}
		c.toolCall(str(item["call_id"]), str(item["name"]), args)
		return nil
	case "function_call_output", "custom_tool_call_output":
		text, err := toolContent(item["output"])
		if err != nil {
			return err
		}
		c.messages = append(c.messages, fields{"role": "tool", "tool_call_id": item["call_id"], "content": text})
		return nil
	case "message", nil:
	default:
		return errors.New("unsupported conversation item")
	}
	role := str(item["role"])
	if role != "user" && role != "system" && role != "assistant" && role != "developer" {
		return errors.New("unsupported message role")
	}
	if text, ok := item["content"].(string); ok {
		c.message(role, text)
		return nil
	}
	var parts contentParts
	flush := func() {
		if len(parts) > 0 {
			c.message(role, parts.content())
			parts = nil
		}
	}
	for _, block := range array(item["content"]) {
		p := object(block)
		switch p["type"] {
		case "input_text", "output_text", "text", "input_image", "image":
			if err := parts.add(p); err != nil {
				return err
			}
		case "thinking", "redacted_thinking":
			continue
		case "tool_use":
			flush()
			c.toolCall(str(p["id"]), str(p["name"]), compactJSON(p["input"]))
		case "tool_result":
			flush()
			text, err := toolContent(p["content"])
			if err != nil {
				return err
			}
			c.messages = append(c.messages, fields{"role": "tool", "tool_call_id": p["tool_use_id"], "content": text})
		default:
			return errors.New("unsupported message content block")
		}
	}
	flush()
	return nil
}

func (c *chatInput) translate(in fields) (fields, error) {
	if !validModelID(str(in["model"])) {
		return nil, errors.New("model required")
	}
	if str(in["previous_response_id"]) != "" || in["conversation"] != nil || in["background"] == true {
		return nil, errors.New("send full history for each request; stored conversations and background runs are unsupported")
	}
	out := selectFields(in, "model", "stream", "temperature", "top_p", "parallel_tool_calls")
	input := in["input"]
	if c.anthropic {
		input = in["messages"]
		if in["system"] != nil {
			if err := c.history(fields{"role": "system", "content": in["system"]}); err != nil {
				return nil, err
			}
		}
		if in["max_tokens"] != nil {
			out["max_tokens"] = in["max_tokens"]
		}
		if in["stop_sequences"] != nil {
			out["stop"] = in["stop_sequences"]
		}
	} else {
		if sys := str(in["instructions"]); sys != "" {
			c.message("system", sys)
		}
		if in["max_output_tokens"] != nil {
			out["max_tokens"] = in["max_output_tokens"]
		}
		if effort := str(object(in["reasoning"])["effort"]); effort != "" {
			out["reasoning_effort"] = effort
		}
	}
	if s, ok := input.(string); ok {
		c.message("user", s)
	} else {
		if len(array(input)) == 0 {
			return nil, errors.New("conversation input required")
		}
		for _, v := range array(input) {
			if err := c.history(object(v)); err != nil {
				return nil, err
			}
		}
	}
	if len(c.messages) == 0 {
		return nil, errors.New("no conversation messages")
	}
	out["messages"] = c.messages
	var tools []fields
	for _, v := range array(in["tools"]) {
		t := object(v)
		fn := selectFields(t, "name", "description", "parameters", "strict")
		switch t["type"] {
		case "function":
		case "custom":
			c.custom[str(t["name"])] = true
			fn["parameters"] = fields{"type": "object", "required": []string{"input"}, "properties": fields{"input": fields{"type": "string"}}}
		case nil:
			if !c.anthropic || t["input_schema"] == nil {
				return nil, errors.New("invalid function tool")
			}
			fn["parameters"] = t["input_schema"]
		default:
			// Clients can include optional server-hosted tools in addition to
			// their own functions. Do not forward or execute hosted tools.
			continue
		}
		tools = append(tools, fields{"type": "function", "function": fn})
	}
	if len(tools) > 0 {
		out["tools"] = tools
		if choice := in["tool_choice"]; choice != nil {
			if s := str(choice); s != "" {
				out["tool_choice"] = s
			} else {
				t := object(choice)
				switch t["type"] {
				case "any":
					out["tool_choice"] = "required"
				case "auto", "none":
					out["tool_choice"] = t["type"]
				case "function", "tool", "custom":
					out["tool_choice"] = fields{"type": "function", "function": fields{"name": t["name"]}}
				default:
					return nil, errors.New("unsupported tool choice")
				}
				if t["disable_parallel_tool_use"] == true {
					out["parallel_tool_calls"] = false
				}
			}
		}
	}
	return out, nil
}

// Translate once, and only if a selected backend needs Chat Completions.
// Retain the original request for a possible native OpenAI fallback.
func adaptChat(w http.ResponseWriter, body map[string]json.RawMessage, anthropic bool) (map[string]json.RawMessage, *chatOutput, error) {
	input := fields{}
	for k, raw := range body {
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return nil, nil, errors.New("invalid request")
		}
		input[k] = v
	}
	c := chatInput{anthropic: anthropic, custom: map[string]bool{}}
	chat, err := c.translate(input)
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string]json.RawMessage, len(chat))
	for k, v := range chat {
		out[k], err = json.Marshal(v)
		if err != nil {
			return nil, nil, errors.New("invalid request")
		}
	}
	return out, newChatOutput(w, c, str(input["model"]), input["stream"] == true), nil
}
