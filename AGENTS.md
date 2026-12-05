# Repository Guidelines

## Development Workflow

Create a separate Git worktree under `.worktrees/` for every development task. Use a dedicated branch for changes, tests, commits, and pull requests. Keep the main worktree available for the `main` branch.

Agents open and update pull requests but never merge into `main`, and never commit or push to `main`; only pull it. Maintainers merge every pull request into `main`, usually with a squash merge. An agent may merge one pull request's branch into another's, for example to stack dependent work. Integrate `main` into a branch with a merge commit instead of `git rebase`.

When running the desktop app or local server for manual testing, use a temporary data directory, for example `famo-desktop -db $T/famo.db -api-info $T/agent-api.json -sync-config $T/famo-sync.json -addr 127.0.0.1:0` or `famo -db $T/famo.db -addr 127.0.0.1:8790`. Do not use your everyday Famo data, Keychain items, or a running Famo app.

## Project Structure & Module Organization

Famo is a local daily todo app with a Go/SQLite backend and React/TypeScript frontend.

- `cmd/famo/`: executable entry point, flags, and shutdown handling.
- `internal/tasks/`: domain models, settings, SQLite persistence, and migrations.
- `internal/server/`: chi HTTP API, local access guards, and static serving.
- `web/src/`: components, API helpers, and styles; reusable UI primitives live in `components/ui/`.
- `web/e2e/`: Playwright browser tests. Go tests live beside their implementation.
- `web/embed.go`: embeds generated `web/dist/` assets into the executable.
- `apple/`: native SwiftUI iOS app. `FamoKit/` is a Swift package with the models, GRDB storage, and sync client; see `apple/README.md`.

Use `README.md` for current behavior and `TODO.md` for planned work.

## Build, Test, and Development Commands

Requires Go 1.26.11+, Node.js 24 LTS+, and npm. Run commands from the repository root unless specified.

- `cd web && npm ci`: install frontend dependencies.
- `make dev-api` and `make dev-web`: run in separate terminals; API uses port 8787, Vite uses 5173 and proxies `/api`.
- `make build`: install dependencies, build the frontend, and compile `bin/famo`; run with `./bin/famo`.
- `make test`: run Go tests with race detection, TypeScript checks, the iOS string drift check, and the production frontend build.
- `swift test --package-path apple/FamoKit`: run the iOS shared-logic tests, including `sync/protocol-v1.json` cases (requires Xcode or the Swift toolchain on macOS).
- After changing `web/src/lib/messages.ts`, run `node apple/scripts/generate-strings.mjs` so the iOS String Catalog stays in sync.
- From `web/`, `npx playwright install chromium` then `npm run test:e2e`: install the browser and run acceptance tests.
- From `web/`, `npm run format:check` or `npm run format`: check or apply Prettier formatting.

## Coding Style & Naming Conventions

Format Go with `gofmt` and tab indentation. Follow existing package boundaries and exported-name conventions. Use strict TypeScript, two-space indentation, single quotes, no semicolons, and trailing commas through Prettier. Name component files in kebab-case, such as `quick-capture.tsx`, and React components in PascalCase.

## Testing Guidelines

Use Go's `testing` package with `*_test.go` files and `Test...` functions. Name browser tests `web/e2e/*.spec.ts`. Cover changed behavior, especially migrations, atomic writes, version conflicts, dates, and editing failures. No numeric coverage threshold is configured. Playwright starts an isolated server on port 8788 with a temporary SQLite database.

## Commit & Pull Request Guidelines

Write commit messages, PR titles, descriptions, and Git/PR communication in English. Recent commits use imperative subjects with `feat:`, `refactor:`, and `docs:` prefixes. Describe behavior changes, link relevant issues, report validation, and include screenshots for UI changes.

## Data & Configuration

Keep SQLite files and generated artifacts untracked. Use `-db` for an alternate database and `-addr` for the listening address. Local API clients need a bearer token: the desktop app pairs clients with a native prompt, and `famo token create -db PATH --name NAME` creates one for the command-line server. The command-line server prints a per-launch browser sign-in link; `FAMO_SIGN_IN_CODE` fixes it for automated tests. Keep tokens out of `agent-api.json` and never store them unhashed in SQLite. Preserve legacy API fields and optimistic version checks when changing task behavior.
