# Lunaris Code CLI

[简体中文](README.zh-CN.md)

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
