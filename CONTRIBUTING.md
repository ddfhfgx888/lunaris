# Contributing to Lunaris

Thanks for helping! 感谢参与。

## Ground rules
- Open an issue before large changes so we can agree on the approach.
- Keep pull requests focused; one topic per PR.
- The API contract in `api/openapi.yaml` is the source of truth – update it with any API change.
- Do not commit secrets, real domains, test credentials or build artefacts.
- UI text is written in Chinese in code and needs an English entry; `npm run i18n:check` must pass (server: `server/internal/i18n/en.json`, Android: `resources/i18n_en.json`).
- Do not copy code from projects under incompatible licences (e.g. AGPL projects we only use as design references).

## Development
```bash
task check                 # tokens + Go vet/tests + Web build
cd server && go test ./...
npm ci && npm run typecheck && npm run i18n:check
```
End-to-end HTTP tests need a **throw-away** database: `LUNARIS_TEST_DATABASE_URL=... go test ./internal/httpapi` (the database is wiped).

## Commit & PR
- Write clear commit messages (imperative mood).
- Add or update tests for behaviour changes.
- Describe what changed and how you verified it in the PR.

## Licensing
Lunaris is licensed under [Apache-2.0](LICENSE). No CLA is required — by submitting a pull request, you agree that your contribution is licensed under the same Apache-2.0 license (per Section 5 of the Apache License 2.0).

## Code of Conduct
Participation is governed by [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md).
