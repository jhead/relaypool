package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tailscale/hujson"
)

func harnessFixture(t *testing.T) (string, func() []harness) {
	t.Helper()
	home := t.TempDir()
	for _, key := range []string{"CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "HERMES_HOME", "OPENCODE_CONFIG", "RELAYPOOL_API_KEY"} {
		t.Setenv(key, "")
	}
	return home, func() []harness {
		return harnesses(home, filepath.Join(home, ".relaypool"), "http://127.0.0.1:11458/v1", "team/chat:4b")
	}
}
func seedHarness(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func TestHarnessAddRemovePreservesUserFiles(t *testing.T) {
	home, scan := harnessFixture(t)
	originals := []string{
		"# user config\nmodel = \"preserve-me\"\n",
		`{"env":{"USER_KEY":"preserve-me"}}`,
		"{\n// comment\n\"providers\": {\"work\": {\"apiKey\":\"preserve-me\"},}, \"other\":true,\n}\n",
		"# user config\nproviders:\n  work:\n    api_key: preserve-me\nother: true\n",
	}
	for i, h := range scan() {
		if h.State != "missing" || h.Snippet == "" {
			t.Fatal(h.ID, h.State)
		}
		if h.ID == "opencode" {
			h.source += "c"
		}
		seedHarness(t, h.source, originals[i])
	}
	for i, h := range scan() {
		if h.State != "ready" {
			t.Fatal(h.Name, h.Note)
		}
		if err := h.apply(false); err != nil {
			t.Fatal(err)
		}
		installed := scan()[i]
		if installed.State != "installed" || installed.InstalledModel != "team/chat:4b" {
			t.Fatal(installed.State)
		}
		if err := installed.apply(false); err == nil {
			t.Fatal("duplicate install")
		}
		data, _ := os.ReadFile(h.Path)
		if !bytes.Contains(data, []byte("127.0.0.1:11458")) {
			t.Fatal("missing endpoint")
		}
		if h.separate {
			b, _ := os.ReadFile(h.source)
			if string(b) != originals[i] {
				t.Fatal("changed default config")
			}
		} else if !bytes.Contains(data, []byte("preserve-me")) {
			t.Fatal("lost user settings")
		}
		if h.ID == "opencode" {
			v, err := hujson.Standardize(bytes.Clone(data))
			if err != nil || !bytes.Contains(v, []byte("@opencode/ai/providers/openai-compatible")) || !bytes.Contains(data, []byte("// comment")) {
				t.Fatal("JSONC lost", err, string(data))
			}
			var cfg fields
			if err := json.Unmarshal(v, &cfg); err != nil {
				t.Fatal(err)
			}
			provider := object(object(cfg["providers"])["relaypool"])
			model := object(object(provider["models"])["team/chat:4b"])
			if model["attachment"] != true || compactJSON(object(model["modalities"])["input"]) != `["text","image"]` {
				t.Fatal("OpenCode image input missing")
			}
		}
		receipt, _ := os.ReadFile(h.receiptPath)
		out, _ := json.Marshal(installed)
		if bytes.Contains(receipt, []byte("preserve-me")) || bytes.Contains(out, []byte("preserve-me")) {
			t.Fatal("copied existing settings")
		}
		if err := installed.apply(true); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(h.source)
		if err != nil || string(b) != originals[i] {
			t.Fatal(home, h.ID, "restore failed")
		}
		if h.separate && regular(h.Path) {
			t.Fatal("profile not removed")
		}
	}
}
func TestHarnessRefusesOverwritesAndDrift(t *testing.T) {
	home, scan := harnessFixture(t)
	items := scan()
	seedHarness(t, items[0].source, "# settings")
	seedHarness(t, items[0].Path, "# pre-existing")
	seedHarness(t, items[1].source, "{}")
	if err := os.Symlink(items[1].source, items[1].Path); err != nil {
		t.Fatal(err)
	}
	seedHarness(t, items[2].source, `{"provider":{"my-gpu":{"url":"http://127.0.0.1:11458/v1"}}}`)
	seedHarness(t, items[3].source, "providers: [")
	for _, h := range scan() {
		if h.apply(false) == nil || h.apply(true) == nil {
			t.Fatal(h.ID, "unsafe change")
		}
	}
	seedHarness(t, items[2].source, `{"provider":{"existing":{}}}`)
	h := scan()[2]
	if !strings.Contains(h.Snippet, "@ai-sdk/openai-compatible") {
		t.Fatal("legacy schema")
	}
	if err := h.apply(false); err != nil {
		t.Fatal(err)
	}
	added := scan()[2]
	seedHarness(t, h.Path, "{}")
	if added.apply(true) == nil || scan()[2].apply(true) == nil {
		t.Fatal("removed user edits")
	}
	if b, _ := os.ReadFile(h.Path); string(b) != "{}" {
		t.Fatal(home, "overwritten")
	}
}
