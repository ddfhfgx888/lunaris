# Lunaris Code CLI

[简体中文](README.zh-CN.md)

## Native CLI

Run `npm run code:native` from the repository root with Go, Node.js, npm and tar installed. Launch `lunaris` from the matching platform folder in `windows/desktop/bin`. Keep the bundled `lunaris-opencode` executable alongside it. Sign in through the device page. Use `/model`, `/session` and `/diff` in the terminal workspace. Local desktop sessions use the same engine. Set `LUNARIS_TRUST_PROJECT_MCP=1` only in trusted projects to enable project MCP commands.

For web distribution, run `npm run code:native -- windows-amd64 darwin-arm64 darwin-amd64 linux-amd64 linux-arm64` before `npm run build:web`. Only built pairs are included.

## Legacy Pi CLI

Terminal coding agent for Lunaris. Runs on **Node 24** and shares the same Pi coding engine, safety guard extension, SSE streaming, and localhost token proxy as the Lunaris Desktop client.

## Usage

From the repository root:

```sh
npm ci --prefix windows/desktop/agent --ignore-scripts
npm run code -- --setup
npm run code -- --models
npm run code -- --dir ./web "Map out the login components and state sources"
npm run code -- --dir ./web --ask
```

- `--setup` connects to your Lunaris server via browser device-code authorization and saves your host & default model to `~/.lunaris/code.json` (HTTPS or localhost HTTP only).
- **Plan mode (default)** exposes read/list/search tools only. Pass `--ask` to allow modifications with interactive approval prompts.
- Interactive commands: `/models`, `/model <slug>`, `/new`, `/exit`.
- `--thinking <none|low|medium|high|max>` sets reasoning effort when supported by the model.
- `--skill ./path/SKILL.md` injects trusted skill instructions (repeatable, up to 16 KiB per file; scripts inside skill directories are not auto-executed).
- Headless/CI usage: provide `LUNARIS_AGENT_TOKEN` via environment variable along with `LUNARIS_HOST` or `--host`.

## Packaging & Tests

```sh
npm run code:pack                  # Builds cli/dist/lunaris-code-0.1.0.tgz
node --test cli/lunaris.test.mjs   # Runs CLI & local mock-server Pi tests
```
