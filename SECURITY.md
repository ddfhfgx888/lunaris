# Security Policy

## Reporting a vulnerability
Please **do not open a public issue**. Report privately through GitHub's *Security → Report a vulnerability* feature on this repository (private vulnerability reporting). Include affected version, steps to reproduce and impact. We aim to acknowledge within 7 days.

## Supported versions
Only the latest release / `main` branch receives security fixes while the project is pre-release.

## Deployment hardening checklist
- Generate fresh `LUNARIS_JWT_SECRET` (≥ 32 chars) and `LUNARIS_SECRET_KEY` (64 hex chars) and back them up offline; losing the latter makes stored channel keys unreadable.
- With the setup wizard or Docker these two are generated into the config file in the data directory / volume: back that up together with the database.
- Finish the setup wizard right after first start; keep the setup token private. Registration is closed by default.
- Serve only over HTTPS; keep PostgreSQL bound to localhost / a private network.
- Leave `LUNARIS_ALLOW_PRIVATE_NET` unset unless your model server is on your own private network: `1` turns off the private-address check for every channel and MCP URL, including MCP URLs added by users.
- Restrict the admin console and enable rate limiting / bot protection at your proxy.
- Rotate upstream API keys if you suspect exposure; they are stored encrypted in the database only.
- Keep regular, tested backups.
