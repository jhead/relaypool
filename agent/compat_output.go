package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// Text is translated incrementally. Function argument chunks can interleave,
// so buffer each call until its complete JSON input is available.
type functionDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}
type chatDelta struct {
	Content string          `json:"content"`
	Calls   []functionDelta `json:"tool_calls"`
}
type chatChunk struct {
	Choices []struct {
		Delta   chatDelta `json:"delta"`
		Message chatDelta `json:"message"`
		Reason  string    `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		Input  int `json:"prompt_tokens"`
		Output int `json:"completion_tokens"`
	} `json:"usage"`
	Error any `json:"error"`
}
type chatOutput struct {
	http.ResponseWriter
	anthropic, stream, sse, failed, ended bool
	status, seq, input, output, total     int
	created                               int64
	id, model, reason                     string
	custom                                map[string]bool
	calls                                 map[int]*functionDelta
	text                                  strings.Builder
	pending                               []byte
	err                                   error
}

func newChatOutput(w http.ResponseWriter, c chatInput, model string, stream bool) *chatOutput {
	return &chatOutput{ResponseWriter: w, anthropic: c.anthropic, custom: c.custom, model: model, stream: stream, calls: map[int]*functionDelta{}, id: randomID(16), created: time.Now().Unix()}
}
func (o *chatOutput) Unwrap() http.ResponseWriter { return o.ResponseWriter }
func (o *chatOutput) WriteHeader(status int) {
	o.status = status
	if status != 200 {
		o.ResponseWriter.WriteHeader(status)
		return
	}
	o.sse = strings.HasPrefix(o.Header().Get("Content-Type"), "text/event-stream")
	if !o.stream {
		return
	}
	o.Header().Set("Content-Type", "text/event-stream")
	o.ResponseWriter.WriteHeader(status)
	if o.anthropic {
		start := o.message([]fields{}, nil)
		o.emit("message_start", fields{"message": start})
	} else {
		r := o.response([]fields{}, "in_progress")
		o.emit("response.created", fields{"response": r})
		o.emit("response.in_progress", fields{"response": r})
	}
}

// A non-streaming response must not commit HTTP 200 before validation.
func (o *chatOutput) FlushError() error {
	if o.status == 200 && !o.stream {
		return nil
	}
	return http.NewResponseController(o.ResponseWriter).Flush()
}
func (o *chatOutput) emit(event string, data fields) {
	if !o.stream || o.err != nil {
		return
	}
	data["type"] = event
	if !o.anthropic {
		data["sequence_number"] = o.seq
		o.seq++
	}
	_, o.err = fmt.Fprintf(o.ResponseWriter, "event: %s\ndata: %s\n\n", event, compactJSON(data))
}
func (o *chatOutput) Write(b []byte) (int, error) {
	if o.status != 200 {
		return o.ResponseWriter.Write(b)
	}
	o.total += len(b)
	if o.total > 32<<20 {
		o.failed = true
		return 0, errors.New("adapter output too large")
	}
	o.pending = append(o.pending, b...)
	if o.sse {
		for {
			i := bytes.IndexByte(o.pending, '\n')
			if i < 0 {
				break
			}
			o.line(o.pending[:i])
			o.pending = o.pending[i+1:]
		}
	}
	return len(b), o.err
}
func (o *chatOutput) line(line []byte) {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return
	}
	data := bytes.TrimSpace(line[5:])
	if string(data) == "[DONE]" {
		o.ended = true
		return
	}
	o.consume(data)
}
func (o *chatOutput) consume(data []byte) {
	var chunk chatChunk
	if json.Unmarshal(data, &chunk) != nil || chunk.Error != nil {
		o.failed = true
		return
	}
	if chunk.Usage != nil {
		o.input = chunk.Usage.Input
		o.output = chunk.Usage.Output
	}
	if len(chunk.Choices) == 0 {
		return
	}
	choice := chunk.Choices[0]
	if choice.Reason != "" {
		o.reason = choice.Reason
	}
	d := choice.Delta
	if !o.sse {
		d = choice.Message
	}
	if d.Content != "" {
		if o.text.Len() == 0 {
			if o.anthropic {
				o.emit("content_block_start", fields{"index": 0, "content_block": fields{"type": "text", "text": ""}})
			} else {
				o.emit("response.output_item.added", fields{"output_index": 0, "item": o.textItem(false)})
				o.emit("response.content_part.added", fields{"item_id": "msg_" + o.id, "output_index": 0, "content_index": 0, "part": textPart("")})
			}
		}
		o.text.WriteString(d.Content)
		if o.anthropic {
			o.emit("content_block_delta", fields{"index": 0, "delta": fields{"type": "text_delta", "text": d.Content}})
		} else {
			o.emit("response.output_text.delta", fields{"item_id": "msg_" + o.id, "output_index": 0, "content_index": 0, "delta": d.Content, "logprobs": []any{}})
		}
	}
	for i, f := range d.Calls {
		if !o.sse {
			f.Index = i
		}
		if f.Index < 0 || f.Index > 255 {
			o.failed = true
			return
		}
		acc := o.calls[f.Index]
		if acc == nil {
			acc = &functionDelta{}
			o.calls[f.Index] = acc
		}
		if f.ID != "" {
			acc.ID = f.ID
		}
		if f.Function.Name != "" {
			acc.Function.Name = f.Function.Name
		}
		acc.Function.Arguments += f.Function.Arguments
	}
}
func textPart(text string) fields {
	return fields{"type": "output_text", "text": text, "annotations": []any{}}
}
func (o *chatOutput) textItem(done bool) fields {
	item := fields{"type": "message", "id": "msg_" + o.id, "role": "assistant", "status": "in_progress", "content": []fields{}}
	if done {
		item["content"] = []fields{textPart(o.text.String())}
		item["status"] = "completed"
	}
	return item
}
func (o *chatOutput) response(items []fields, status string) fields {
	r := fields{"object": "response", "id": "resp_" + o.id, "created_at": o.created, "model": o.model, "output": items, "status": status, "error": nil, "incomplete_details": nil, "store": false, "usage": nil}
	if status != "in_progress" {
		r["usage"] = fields{"input_tokens": o.input, "output_tokens": o.output, "total_tokens": o.input + o.output, "input_tokens_details": fields{"cached_tokens": 0}, "output_tokens_details": fields{"reasoning_tokens": 0}}
	}
	if status == "incomplete" {
		r["incomplete_details"] = fields{"reason": "max_output_tokens"}
	}
	return r
}
func (o *chatOutput) message(items []fields, stop any) fields {
	return fields{"id": "msg_" + o.id, "type": "message", "role": "assistant", "content": items, "model": o.model, "stop_reason": stop, "stop_sequence": nil, "usage": fields{"input_tokens": o.input, "output_tokens": o.output}}
}
func (o *chatOutput) textDone() fields {
	if o.anthropic {
		o.emit("content_block_stop", fields{"index": 0})
		return fields{"type": "text", "text": o.text.String()}
	}
	item := o.textItem(true)
	o.emit("response.output_text.done", fields{"item_id": item["id"], "output_index": 0, "content_index": 0, "text": o.text.String(), "logprobs": []any{}})
	o.emit("response.content_part.done", fields{"item_id": item["id"], "output_index": 0, "content_index": 0, "part": textPart(o.text.String())})
	o.emit("response.output_item.done", fields{"output_index": 0, "item": item})
	return item
}
func (o *chatOutput) toolDone(f *functionDelta, i int) fields {
	if f.ID == "" {
		f.ID = "call_" + randomID(10)
	}
	name, args := f.Function.Name, f.Function.Arguments
	if args == "" {
		args = "{}"
	}
	if name == "" {
		return nil
	}
	if o.anthropic {
		var input fields
		if json.Unmarshal([]byte(args), &input) != nil || input == nil {
			return nil
		}
		item := fields{"type": "tool_use", "id": f.ID, "name": name, "input": fields{}}
		o.emit("content_block_start", fields{"index": i, "content_block": item})
		o.emit("content_block_delta", fields{"index": i, "delta": fields{"type": "input_json_delta", "partial_json": args}})
		o.emit("content_block_stop", fields{"index": i})
		item["input"] = input
		return item
	}
	kind, key, event := "function_call", "arguments", "response.function_call_arguments"
	if o.custom[name] {
		var data struct {
			Input *string `json:"input"`
		}
		if json.Unmarshal([]byte(args), &data) != nil || data.Input == nil {
			return nil
		}
		args = *data.Input
		kind, key, event = "custom_tool_call", "input", "response.custom_tool_call_input"
	}
	item := fields{"type": kind, "id": "fc_" + randomID(12), "status": "in_progress", "call_id": f.ID, "name": name, key: ""}
	o.emit("response.output_item.added", fields{"output_index": i, "item": item})
	o.emit(event+".delta", fields{"item_id": item["id"], "output_index": i, "delta": args})
	o.emit(event+".done", fields{"item_id": item["id"], "output_index": i, key: args, "name": name})
	item[key] = args
	item["status"] = "completed"
	o.emit("response.output_item.done", fields{"output_index": i, "item": item})
	return item
}
func (o *chatOutput) invalid() {
	const msg = "The backend returned an incomplete or unsupported chat response."
	if !o.stream {
		reject(o.ResponseWriter, 502, msg)
		return
	}
	if o.anthropic {
		o.emit("error", fields{"error": fields{"type": "api_error", "message": msg}})
	} else {
		response := o.response([]fields{}, "failed")
		response["error"] = fields{"code": "server_error", "message": msg}
		o.emit("response.failed", fields{"response": response})
	}
}
func (o *chatOutput) finish() {
	if o.status != 200 || o.err != nil {
		return
	}
	if o.sse {
		o.line(o.pending)
	} else {
		o.consume(o.pending)
	}
	if o.failed || o.sse && !o.ended && o.reason == "" || o.text.Len() == 0 && len(o.calls) == 0 {
		o.invalid()
		return
	}
	items := []fields{}
	if o.text.Len() > 0 {
		items = append(items, o.textDone())
	}
	var keys []int
	for k := range o.calls {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	for _, k := range keys {
		item := o.toolDone(o.calls[k], len(items))
		if item == nil {
			o.invalid()
			return
		}
		items = append(items, item)
	}
	var result fields
	if o.anthropic {
		stop := "end_turn"
		if len(o.calls) > 0 {
			stop = "tool_use"
		}
		if o.reason == "length" {
			stop = "max_tokens"
		}
		result = o.message(items, stop)
		o.emit("message_delta", fields{"delta": fields{"stop_reason": stop, "stop_sequence": nil}, "usage": result["usage"]})
		o.emit("message_stop", fields{})
	} else {
		status := "completed"
		if o.reason == "length" {
			status = "incomplete"
		}
		result = o.response(items, status)
		o.emit("response."+status, fields{"response": result})
	}
	if !o.stream {
		send(o.ResponseWriter, 200, result)
	}
}
