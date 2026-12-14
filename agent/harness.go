package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/tailscale/hujson"
	"gopkg.in/yaml.v3"
)

// Run in the user's CLI process, never via the network or an inference request.
type harness struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Path           string `json:"path"`
	State          string `json:"state"`
	Note           string `json:"note"`
	Command        string `json:"command"`
	Snippet        string `json:"snippet"`
	Revision       string `json:"revision"`
	InstalledModel string `json:"installed_model,omitempty"`
	model          string
	source         string
	separate       bool
	before, after  []byte
	offset         int
	receiptPath    string
	receipt        harnessReceipt
}

// Store only hashes and insertion boundaries. User configuration never goes
// into a receipt, CLI output, the clipboard snippet or the control plane.
type harnessReceipt struct {
	Before, After string
	Offset, Size  int
	Model         string
}

func digestConfig(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func shellArg(s string) string     { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
func prettyJSON(v any) string      { data, _ := json.MarshalIndent(v, "", "  "); return string(data) + "\n" }
func harnessHome(key, fallback string) string {
	if v := os.Getenv(key); filepath.IsAbs(v) {
		return v
	}
	return fallback
}
func harnesses(home, dir, base, model string) []harness {
	codex := harnessHome("CODEX_HOME", filepath.Join(home, ".codex"))
	claude := harnessHome("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	oc := filepath.Join(harnessHome("XDG_CONFIG_HOME", filepath.Join(home, ".config")), "opencode", "opencode.json")
	if file := os.Getenv("OPENCODE_CONFIG"); filepath.IsAbs(file) && (filepath.Ext(file) == ".json" || filepath.Ext(file) == ".jsonc") {
		oc = file
	} else if _, err := os.Lstat(oc + "c"); err == nil {
		oc += "c"
	}
	hermes := filepath.Join(harnessHome("HERMES_HOME", filepath.Join(home, ".hermes")), "config.yaml")
	tomlModel, _ := json.Marshal(model)
	profile := fmt.Sprintf("model = %s\nmodel_provider = \"relaypool\"\nweb_search = \"disabled\"\n\n[model_providers.relaypool]\nname = \"RelayPool\"\nbase_url = %q\nwire_api = \"responses\"\n", tomlModel, base)
	if os.Getenv("RELAYPOOL_API_KEY") != "" {
		profile += "env_key = \"RELAYPOOL_API_KEY\"\n"
	}
	claudePath := filepath.Join(claude, "relaypool.settings.json")
	env := map[string]string{"ANTHROPIC_BASE_URL": strings.TrimSuffix(base, "/v1"), "ANTHROPIC_AUTH_TOKEN": "local", "ANTHROPIC_MODEL": model, "ANTHROPIC_DEFAULT_HAIKU_MODEL": model, "ANTHROPIC_DEFAULT_SONNET_MODEL": model, "ANTHROPIC_DEFAULT_OPUS_MODEL": model}
	claudeCmd := "claude --settings " + shellArg(claudePath)
	if os.Getenv("RELAYPOOL_API_KEY") != "" {
		delete(env, "ANTHROPIC_AUTH_TOKEN")
		claudeCmd = "ANTHROPIC_AUTH_TOKEN=\"$RELAYPOOL_API_KEY\" " + claudeCmd
	}
	configs := []harness{
		{ID: "codex", Name: "Codex", source: filepath.Join(codex, "config.toml"), Path: filepath.Join(codex, "relaypool.config.toml"), separate: true, Snippet: profile, Command: "codex --profile relaypool"},
		{ID: "claude", Name: "Claude Code", source: filepath.Join(claude, "settings.json"), Path: claudePath, separate: true, Snippet: prettyJSON(map[string]any{"env": env}), Command: claudeCmd},
		{ID: "opencode", Name: "OpenCode", source: oc, Path: oc, Command: "opencode --model " + shellArg("relaypool/"+model)},
		{ID: "hermes", Name: "Hermes", source: hermes, Path: hermes, Command: "hermes chat --provider relaypool --model " + shellArg(model)},
	}
	for i := range configs {
		h := &configs[i]
		h.receiptPath = filepath.Join(dir, "harness-"+h.ID+"-"+digestConfig([]byte(h.Path))[:16]+".json")
		h.model = model
		h.inspect(base, model)
		h.Revision = digestConfig([]byte(h.Path + "\x00" + h.State + "\x00" + h.Snippet + "\x00" + digestConfig(h.before)))
	}
	return configs
}

func regular(path string) bool {
	f, err := os.Lstat(path)
	return err == nil && f.Mode().IsRegular()
}
func readHarness(path string) ([]byte, error) {
	if !regular(path) {
		return nil, errors.New("not a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 2<<20+1))
	if len(b) > 2<<20 {
		return nil, errors.New("file too large")
	}
	return b, err
}
func (h *harness) inspect(base, model string) {
	h.State = "manual"
	h.Note = "Existing settings need a manual edit."
	if h.ID == "opencode" {
		h.openCode([]byte("{}"), base, model)
	}
	if h.ID == "hermes" {
		h.hermes(nil, base)
	}
	// Never open the main Codex or Claude Code config. Only check existence.
	current, readErr := readHarness(h.Path)
	_, statErr := os.Lstat(h.Path)
	if statErr == nil && readErr != nil {
		return
	}
	if statErr != nil && !os.IsNotExist(statErr) {
		return
	}
	h.before = current
	if !h.separate && statErr == nil {
		if info, err := os.Lstat(h.Path); err != nil || info.Mode().Perm()&0200 == 0 {
			h.Note = "This file is read-only. Copy the configuration to merge it manually."
			return
		}
	}
	if raw, err := readHarness(h.receiptPath); err == nil {
		if json.Unmarshal(raw, &h.receipt) == nil && digestConfig(current) == h.receipt.After {
			h.State = "installed"
			h.Note = "Added by RelayPool. Remove to restore the original file."
			h.InstalledModel = h.receipt.Model
			if h.ID == "opencode" {
				h.openCode(current, base, h.InstalledModel)
				h.Command = "opencode --model " + shellArg("relaypool/"+h.InstalledModel)
			}
			if h.ID == "hermes" {
				h.Command = "hermes chat --provider relaypool --model " + shellArg(h.InstalledModel)
			}
			return
		}
		h.Note = "File changed after setup. Keeping your edits."
		return
	}
	if !regular(h.source) {
		h.State = "missing"
		h.Note = "No regular configuration file detected."
		return
	}
	if h.separate {
		if statErr == nil {
			h.Note = "Profile already exists. RelayPool won’t overwrite it."
			return
		}
		h.after = []byte(h.Snippet)
		h.Note = "Creates a separate profile. Your default stays unchanged."
	} else {
		h.Note = "Adds one provider and keeps your current default."
		if bytes.Contains(current, []byte(base)) || bytes.Contains(bytes.ToLower(current), []byte("relaypool")) {
			if h.ID == "opencode" {
				h.openCode(current, base, model)
			}
			h.State = "existing"
			h.Note = "Found a RelayPool reference. Keep your existing provider ID when merging manually."
			return
		}
		ok := false
		if h.ID == "opencode" {
			ok = h.openCode(current, base, model)
		} else {
			ok = h.hermes(current, base)
		}
		if !ok {
			h.Note = "Unsupported layout. Copy the snippet to merge manually."
			return
		}
	}
	h.State = "ready"
}

func (h *harness) insert(data []byte, offset int, block string) {
	h.offset = offset
	h.after = append(append(append([]byte{}, data[:offset]...), block...), data[offset:]...)
}
func (h *harness) openCode(data []byte, base, model string) bool {
	root, err := hujson.Parse(data)
	object, ok := root.Value.(*hujson.Object)
	if err != nil || !ok {
		return false
	}
	key := "providers"
	target := root
	nested := false
	for _, m := range object.Members {
		k := m.Name.Value.(hujson.Literal).String()
		if k == "providers" || k == "provider" {
			if nested {
				return false
			}
			key = k
			target = m.Value
			nested = true
		}
	}
	settings := map[string]string{"baseURL": base, "apiKey": "local"}
	if os.Getenv("RELAYPOOL_API_KEY") != "" {
		settings["apiKey"] = "{env:RELAYPOOL_API_KEY}"
	}
	// Let OpenCode send attachments to the selected route. The upstream
	// decides whether the resolved model accepts image input.
	profile := map[string]any{"name": "RelayPool · " + model, "attachment": true,
		"modalities": map[string][]string{"input": {"text", "image"}, "output": {"text"}}}
	entry := map[string]any{"name": "RelayPool", "models": map[string]any{model: profile}}
	if key == "provider" {
		entry["npm"] = "@ai-sdk/openai-compatible"
		entry["options"] = settings
	} else {
		entry["package"] = "@opencode/ai/providers/openai-compatible"
		entry["settings"] = settings
	}
	provider := map[string]any{"relaypool": entry}
	snippet := map[string]any{key: provider}
	h.Snippet = prettyJSON(snippet)
	obj, ok := target.Value.(*hujson.Object)
	if !ok {
		return false
	}
	for _, m := range obj.Members {
		if strings.EqualFold(m.Name.Value.(hujson.Literal).String(), "relaypool") {
			return false
		}
	}
	indent := ""
	value := snippet
	if nested {
		value = provider
		indent = "  "
	}
	b, _ := json.MarshalIndent(value, indent, "  ")
	block := strings.TrimSuffix(string(b[1:]), "\n"+indent+"}")
	if len(obj.Members) > 0 {
		block += ","
	} else {
		block += "\n" + indent
	}
	h.insert(data, target.StartOffset+1, block)
	if _, err = hujson.Parse(h.after); err != nil {
		return false
	}
	return strings.HasSuffix(h.Path, ".jsonc") || json.Valid(h.after)
}

func (h *harness) hermes(data []byte, base string) bool {
	const key = "providers:"
	record := fmt.Sprintf("  relaypool:\n    base_url: %q\n    api_key: \"local\"\n    api_mode: chat_completions\n", base)
	if os.Getenv("RELAYPOOL_API_KEY") != "" {
		record = strings.Replace(record, "api_key: \"local\"", "key_env: RELAYPOOL_API_KEY", 1)
	}
	h.Snippet = key + "\n" + record
	var root yaml.Node
	if yaml.Unmarshal(data, &root) != nil {
		return false
	}
	offset := len(data)
	block := h.Snippet
	if len(data) > 0 && data[len(data)-1] != '\n' {
		block = "\n" + block
	}
	if len(root.Content) > 0 {
		obj := root.Content[0]
		if obj.Kind != yaml.MappingNode || obj.Style&yaml.FlowStyle != 0 || obj.Column != 1 {
			return false
		}
		lines := bytes.SplitAfter(data, []byte("\n"))
		for i := 0; i < len(obj.Content); i += 2 {
			k, v := obj.Content[i], obj.Content[i+1]
			if k.Value != "providers" {
				continue
			}
			if v.Kind != yaml.MappingNode || v.Style&yaml.FlowStyle != 0 || v.Column != 3 || k.Line >= v.Line {
				return false
			}
			offset = 0
			for _, l := range lines[:k.Line] {
				offset += len(l)
			}
			block = record
		}
	}
	h.insert(data, offset, block)
	decoder := yaml.NewDecoder(bytes.NewReader(h.after))
	var check map[string]any
	if decoder.Decode(&check) != nil || decoder.Decode(new(any)) != io.EOF {
		return false
	}
	providers, _ := check["providers"].(map[string]any)
	return providers["relaypool"] != nil
}

func (h harness) apply(remove bool) error {
	if remove && h.State != "installed" || !remove && h.State != "ready" {
		return errors.New(h.Note)
	}
	if err := os.MkdirAll(filepath.Dir(h.receiptPath), 0700); err != nil {
		return err
	}
	current, err := readHarness(h.Path)
	if h.separate && !remove {
		if _, err := os.Lstat(h.Path); !os.IsNotExist(err) {
			return errors.New("profile already exists")
		}
	} else if err != nil || !bytes.Equal(current, h.before) {
		return errors.New("file changed, refresh and retry")
	}
	if remove {
		r := h.receipt
		if r.Offset < 0 || r.Offset > len(current) || r.Size < 1 || r.Size > len(current)-r.Offset {
			return errors.New("invalid setup receipt")
		}
		original := append(append([]byte{}, current[:r.Offset]...), current[r.Offset+r.Size:]...)
		if digestConfig(original) != r.Before {
			return errors.New("cannot verify original settings")
		}
		if h.separate {
			err = os.Remove(h.Path)
		} else {
			err = writeFile(filepath.Dir(h.Path), filepath.Base(h.Path), original)
		}
		if err != nil {
			return err
		}
		return os.Remove(h.receiptPath)
	}
	receipt := harnessReceipt{digestConfig(h.before), digestConfig(h.after), h.offset, len(h.after) - len(h.before), h.model}
	if err = writeExclusive(h.receiptPath, []byte(prettyJSON(receipt))); err != nil {
		return err
	}
	if h.separate {
		err = writeExclusive(h.Path, h.after)
	} else {
		err = writeFile(filepath.Dir(h.Path), filepath.Base(h.Path), h.after)
	}
	if err != nil {
		_ = os.Remove(h.receiptPath)
	}
	return err
}

func writeExclusive(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".relaypool-pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}

func harnessCommand(dir string, args []string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New(usage)
	}
	action := args[0]
	args = args[1:]
	id := ""
	if action != "list" {
		if len(args) == 0 {
			return errors.New(usage)
		}
		id = args[0]
		args = args[1:]
	}
	f := flag.NewFlagSet("harness", flag.ContinueOnError)
	model := f.String("model", "auto", "Pool or model ID")
	revision := f.String("revision", "", "Require a matching preview")
	if err = f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || !validModelID(*model) || strings.ContainsAny(*model, "{}$") {
		return errors.New(usage)
	}
	addr := os.Getenv("RELAYPOOL_LISTEN")
	if addr == "" {
		addr = address
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil || !loopback(host) || permittedURL("http://"+addr, false) != nil {
		return errors.New("invalid local router address")
	}
	configs := harnesses(home, dir, "http://"+addr+"/v1", *model)
	if action == "list" {
		return json.NewEncoder(os.Stdout).Encode(configs)
	}
	for _, h := range configs {
		if h.ID != id {
			continue
		}
		switch action {
		case "show":
			fmt.Print(h.Snippet)
			return nil
		case "add", "remove":
			if *revision != "" && *revision != h.Revision {
				return errors.New("settings changed since preview; review the updated file before continuing")
			}
			return h.apply(action == "remove")
		}
	}
	return errors.New(usage)
}
