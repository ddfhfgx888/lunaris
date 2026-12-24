<div align="center">

# 🌙 Lunaris

**Self-hosted, multi-user AI workspace — on Web, Windows and Android.**
Bring your own models — OpenAI-compatible endpoints or native Gemini, Anthropic, Vertex AI, Azure and Bedrock. Keep your data. Run it your way.

[中文](README.zh-CN.md) · [Setup](docs/SETUP.md) · [Deploy](docs/DEPLOY.md) · [API](api/openapi.yaml) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

![License](https://img.shields.io/badge/license-AGPL--3.0-blue)
![Go](https://img.shields.io/badge/backend-Go-00ADD8)
![React](https://img.shields.io/badge/web-React%20%2B%20TypeScript-61DAFB)
![Android](https://img.shields.io/badge/android-Kotlin%20%2B%20Compose-3DDC84)
![i18n](https://img.shields.io/badge/UI-%E4%B8%AD%E6%96%87%20%7C%20English-8A63D2)
![Status](https://img.shields.io/badge/status-pre--release-orange)

</div>

---

## Why Lunaris?

Most AI front-ends are either a single-user chat box or a hosted service you rent. Lunaris is a **complete platform you deploy yourself**: accounts, teams, an admin console, usage accounting, model routing, tools and native clients.

- 🔌 **Any model, no lock-in.** Connect any OpenAI-compatible endpoint (OpenRouter, model vendors, your own gateway) or use native protocols for Google Gemini, Anthropic, Vertex AI, Azure OpenAI/Foundry and AWS Bedrock (see [docs/PROVIDERS.md](docs/PROVIDERS.md) for what is tested and what is not). Nothing is pre-configured; channel keys are stored encrypted.
- 🚀 **Set up in the browser.** One script brings up the stack; a first-run wizard creates the admin account, your branding, billing and the first model channel.
- 🧠 **Hybrid mode.** Pick `auto` and each request goes to a fast, standard, strong, code or vision model, with automatic fallback when an upstream fails.
- 🧑‍🤝‍🧑 **Built for teams.** Roles, organizations, shared knowledge bases, shared assistants, audit log.
- 🧰 **Tools that extend the model.** [MCP](https://modelcontextprotocol.io) connectors, skills, plugins, a local desktop agent and an optional cloud sandbox.
- 💳 **Billing when you want it.** Plans, quotas, redeem codes and online payments — or switch it all off.
- 🌏 **Chinese and English.** Follows the system language, and every user can override it.
- 🎨 **Your brand.** Name, logo, icon and accent colour are settings, not code.

## Features

| Area | Highlights |
| --- | --- |
| Chat | Streaming, Markdown + LaTeX, attachments, voice in/out, image generation, artifacts, memory, automatic titles |
| Models | OpenAI-compatible and native provider channels (Gemini, Anthropic, Vertex, Azure, Bedrock), per-model capability table, model presets, routing groups, hybrid mode, per-plan model access |
| Projects & code | Projects with sub-threads, coding sessions on your computer or in a sandbox |
| Teams | Team spaces with their own seat-based plan, roles and invitations, shared chats, projects and knowledge bases (documents and PDF), usage limits per member or pooled. [Set the seat price](docs/SETUP.md) before launch |
| Admin | Users, channels, plans, audit log, redeem codes, usage / revenue reports, scheduled tasks |
| Clients | Web, Windows desktop (Electron), Android (Kotlin + Compose) |

## Architecture

```mermaid
flowchart LR
  W[Web] & D[Windows desktop] & A[Android] -->|HTTPS / SSE| B[Go backend]
  B --> P[(PostgreSQL)]
  B --> U[Model providers]
  B -.-> S[Sandbox nodes]
  B -.-> M[Media worker]
  D -.->|WebSocket| B
```

## Quick start

On a Debian 13 server, inside the repository:

```bash
sudo ./deploy/docker/install.sh                    # local only, 127.0.0.1:8080
sudo ./deploy/docker/install.sh chat.example.com   # your domain with automatic HTTPS
```

The script prints a setup link with a one-time token. Open it and follow the wizard.
Already have Docker, or prefer systemd? See [docs/SETUP.md](docs/SETUP.md) and [docs/DEPLOY.md](docs/DEPLOY.md).
Cloud sandbox nodes are optional and installed separately: [docs/SANDBOX.md](docs/SANDBOX.md).

## Development

Requirements: **Go** (version in `server/go.mod`), **Node 22+**, **PostgreSQL 17**, optionally [go-task](https://taskfile.dev).

```bash
docker compose -f infra/dev/docker-compose.yml up -d   # PostgreSQL on port 5433
cp .env.example .env                                   # fill in the secrets
set -a; . ./.env; set +a                               # the backend reads the environment, not the file
cd server && go run ./cmd/backend                      # http://127.0.0.1:8080
npm ci && npm run web                                  # in the repository root: http://localhost:5173
```

`node scripts/fake-upstream.mjs` starts a fake model server at `http://127.0.0.1:9100/v1` (set `LUNARIS_ALLOW_PRIVATE_NET=1` to reach it).

Checks: `task check`, `npm run typecheck`, `npm run i18n:check`.

## Repository layout

| Path | What it is |
| --- | --- |
| `server/` | Go backend, sandbox agent, media worker |
| `packages/ui/` | React UI shared by web and desktop |
| `web/` | Web entry point; the public website is in `web/site/` |
| `windows/desktop/` | Desktop client (Electron, local agent, local MCP) |
| `android/` | Android client |
| `api/` | OpenAPI contract and change notes |
| `design-tokens/` | Design tokens → themes for all clients |
| `deploy/`, `infra/` | Docker setup, sandbox and media node installers |
| `docs/` | Guides and design notes |

## Status and roadmap

Lunaris is **pre-release**.

Tested on one Debian 13 (amd64) virtual machine: the Docker and systemd installs, the setup wizard, chat and file upload, inviting a user, signing in after a restart, upgrading, uninstalling the systemd install, and a sandbox node.

### Known limitations

- **Real services:** model providers, payment gateways and Google sign-in have only been tested against simulated services.
- **Platforms not verified:** Ubuntu, Debian 12, arm64, automatic HTTPS certificates, and recovery after a full host reboot.
- **Password reset:** existing API keys and agent tokens stay valid. Revoke them separately if an account was compromised.
- **Refunds:** when a gateway refund times out, the order waits for an administrator to check it at the gateway. Lunaris does not check or resend it automatically.
- **Language:** some texts are still Chinese in the English interface, such as built-in plan descriptions and persona names.

Reports are welcome.

### Roadmap

- [ ] Verify the installers on Ubuntu, Debian 12 and arm64
- [ ] Test providers with real accounts
- [ ] Screenshots and a demo
- [ ] More interface languages
- [ ] Published, signed client releases

## Contributing

Issues and pull requests are welcome — read [CONTRIBUTING.md](CONTRIBUTING.md) first. Report vulnerabilities privately as described in [SECURITY.md](SECURITY.md).

## License

[GNU AGPL-3.0](LICENSE). If you run a modified version for others, set `LUNARIS_SOURCE_URL` to your own source code. Third-party notices: [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). The name and logo are covered by [TRADEMARKS.md](TRADEMARKS.md).

> ⚠️ Read the [security checklist](SECURITY.md) before exposing an instance to the internet.
