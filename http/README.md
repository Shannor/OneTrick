# Interactive HTTP Scratchpad

Lightweight `.http` files for ad-hoc manual endpoint checks in JetBrains IDEs (GoLand / IntelliJ / Air).

> **Automated E2E tests** live in Go (`e2e_*_test.go`) using the generated typed OpenAPI client (`api.ClientWithResponses`), an isolated Firestore emulator project per test, and a programmable fake Bungie HTTP server:
>
> ```bash
> make emulator
> make test-e2e
> ```

## Manual Usage

1. Copy `http/http-client.private.env.json.example` to `http/http-client.private.env.json` (git-ignored) and fill in your local IDs / tokens.
2. Start the server (`make run`) or select the `prod` environment in the JetBrains HTTP Client selector.
3. Open `http/local.http` (general endpoints) or `http/live-bungie.http` (OAuth / Bungie-backed endpoints) and click the gutter Run icon on any request.
