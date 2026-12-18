# Connect a coding client

Choose a trusted pool with a tool-capable model. The selected backend receives your prompts, code and tool results. A team relay can also see requests it handles. The `auto` pool may include hosted APIs.

## On Mac

1. In **Overview → Connect a client**, choose a client.
2. Choose a model or pool. Review the file path and preview. **Copy config** copies just the generated snippet.
3. If RelayPool detects a supported user configuration, choose **Add profile** or **Add provider**. For manual setup, save a separate profile or merge the provider section into your existing file. Keep any other providers.
4. Use **Copy command** to launch a new session. Check **Overview → Workloads** for its first request.

The scan checks configuration files, so a client may show **Copy setup** before its first run. Existing RelayPool entries belong to you. RelayPool leaves them alone, including entries using a different provider ID.

## From a terminal

Use the CLI as the account that runs the coding client. It works on Linux, WSL and macOS. Replace `codex` with `claude`, `opencode` or `hermes`. The model defaults to `auto`. Use a named pool or an exact model ID to narrow the selection.

```sh
relaypool harness list
relaypool harness show codex --model everyday
relaypool harness add codex --model everyday
codex --profile relaypool
```

Run `relaypool harness remove codex` to undo the change. Use `relaypool harness list` for the generated command, including custom paths and model names.

## What changes

| Client | File detected by default | Action |
| --- | --- | --- |
| [Codex](https://developers.openai.com/codex/config-advanced/) | `~/.codex/config.toml` | Creates `~/.codex/relaypool.config.toml`. Start with `codex --profile relaypool` on Codex CLI 0.134.0 or newer. |
| [Claude Code](https://code.claude.com/docs/en/cli-reference) | `~/.claude/settings.json` | Creates `~/.claude/relaypool.settings.json`. Launch with `claude --settings ~/.claude/relaypool.settings.json`. |
| [OpenCode](https://opencode.ai/docs/providers/) | `~/.config/opencode/opencode.jsonc` or `opencode.json` | Adds a `relaypool` provider. Supports current `providers` and existing legacy `provider` layouts. Launch with `opencode --model relaypool/auto`. |
| [Hermes](https://hermesagent.com/docs/user-guide/configuration) | `~/.hermes/config.yaml` | Adds an entry under `providers`. Launch with `hermes chat --provider relaypool --model auto`. |

The Mac app and CLI check the environment they run in, including `CODEX_HOME`, `CLAUDE_CONFIG_DIR`, `XDG_CONFIG_HOME`, an absolute `OPENCODE_CONFIG` JSON or JSONC path, and `HERMES_HOME`. If a shell sets a custom path that the Mac app cannot see, run the CLI in that shell. Check the displayed path before applying.

**Safe removal.** Codex and Claude Code keep their original default files. OpenCode and Hermes get an insertion that preserves existing text and comments. RelayPool keeps hashes, insertion boundaries and the selected model under `~/.relaypool`. **Remove** is available only while the installed file matches the recorded hash. A later manual edit, symlink, unsupported layout or conflicting entry requires manual setup or removal. The local HTTP API cannot edit client configuration files.

## Compatibility

[Codex uses Responses](https://developers.openai.com/codex/config-reference/), and [Claude Code uses Messages](https://code.claude.com/docs/en/llm-gateway). For [OpenAI API resources](../agent/README.md#openai-api), RelayPool keeps Responses in the native format on both local and team routes. Other routes translate Responses to Chat Completions. Messages always uses the translator. OpenCode and Hermes use Chat Completions directly. All four follow your routing, pause, privacy and provider limits.

**Shared OpenAI requests** require v0.2.18 or later on both the requesting device and the key host. Use `store: false` and replay the complete output, including reasoning and function call items, before sending tool results. Select an OpenAI-only pool to keep every turn on that protocol.

The adapters cover stateless text, image input, streamed replies, function declarations, calls and tool results. They need full conversation history each turn. Tool arguments arrive after assembly. Hosted tools, server-side conversations, extended thinking blocks, token counting and background runs are outside this subset. Select a model with enough context for the client’s instructions and tools.

**[OpenAI](../agent/README.md#openai-api)** and **[OpenRouter vision](../agent/README.md#openrouter-image-input)** accept Chat Completions `image_url`, Responses `input_image`, and Messages `image` blocks with a URL or inline base64 data. This includes screenshots in tool results. Use a direct image reference instead of a provider file ID. The selected model decides what it can process.

New OpenCode snippets declare text and image input. If an older RelayPool profile prevents attachments, review its settings and re-add the provider from **Overview** or merge `"attachment": true, "modalities": {"input": ["text", "image"], "output": ["text"]}` into the model entry. Upgrading RelayPool leaves existing client files unchanged.

The default endpoint is `http://127.0.0.1:11458/v1`. Set `RELAYPOOL_LISTEN` in the setup environment for a different loopback port. If you require `RELAYPOOL_API_KEY`, export it for both setup and launch. The generated configuration refers to the variable instead of copying its value. Provider credentials stay on the router hosting that resource.
