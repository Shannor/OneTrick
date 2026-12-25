# One Trick Golang Backend

This server powers the One Trick Destiny 2 Application. It provides a RESTful API for the frontend application, interacting with the Bungie Destiny 2 API and storing data in Google Cloud Firestore.

## Project Layout

The project follows Pragmatic Hexagonal Architecture (Ports & Adapters):

- **`core/`**: Pure domain models (`core/domain`, `core/gamemode`, `core/inventory`) plus flat peer domain services and cross-domain workflows (`activity`, `aggregate`, `auth`, `baseline`, `fireteam`, `goal`, `session`, `sessionstart`, `snapshot`, `stats`, `telemetry`, `ticker`, `user`). Zero imports of OpenAPI DTOs, HTTP/Firestore SDKs, or adapters. (The former `services/` directory has been removed and its responsibilities migrated into `core/` and `adapters/`.)
- **`adapters/`**:
  - `adapters/driven/{bungie,cache,firestore}`: Permanent I/O and anti-corruption adapters implementing consumer-defined `core/` ports.
  - `adapters/driving/http`: Request/response DTO converters between `api.*` and `core/*`.
- **`openapi/`**: Split One Trick OpenAPI source spec (`openapi.yaml`, `paths/`, `components/schemas/`), bundled into root `openapi.yaml` by `make generate`.
- **`api/`**: Generated OpenAPI server and client code (`api.gen.go`, `client.gen.go`) plus `oapi-codegen` configuration.
- **`clients/`**: Generated clients for external services, specifically the Bungie Destiny 2 API (`clients/bungie/`).
- **`logger/`**: Canonical wide-event logging middleware and helpers built on `canonical-logger` (`clog`).
- **`main.go`**: Composition root wiring driven adapters, core services/workflows, and HTTP server.
- **`impl.go` and `handlers_*.go`**: Thin HTTP driving adapter handlers implementing the generated OpenAPI server interface.
- **`generator/`**: Tools for code generation.
- **`validator/`**: Validation logic.

## Getting Started

### Prerequisites

- Go 1.26.4+
- Make
- Node.js and npm (used by `make generate` to run Redocly via `npx`)
- Access to the Google Cloud Firestore project (credentials required)

### Setup

1. **Install dependencies:**

    ```bash
    go mod tidy
    ```

2. **Generate API code:**
    If you make changes under `openapi/` or in `clients/bungie/overlay.yaml`, run:

    ```bash
    make generate
    ```

    This bundles `openapi/` into root `openapi.yaml` and regenerates `api/api.gen.go`, `api/client.gen.go`, and the Bungie client.

    To pull a newer upstream Bungie OpenAPI specification without overwriting local customizations, run:

    ```bash
    make sync-bungie-spec
    ```

3. **Run Tests:**

    ```bash
    go test ./...
    ```

4. **Run the Server:**

    ```bash
    go run .
    ```

## Development

### General Instructions

- The project uses **Google Cloud Firestore** as the main database.
- **Architecture**: Driving HTTP adapters (`impl.go`, `adapters/driving/http`) -> Core services/workflows (`core/*`) -> Driven adapters (`adapters/driven/{firestore,bungie,cache}`).
- **OpenAPI**:
  - One Trick API: Split source specs live in `openapi/` (`openapi.yaml`, `openapi/paths/`, `openapi/components/schemas/`), bundled into root `openapi.yaml` by `make generate`. Never hand-edit root `openapi.yaml`, `api/api.gen.go`, or `api/client.gen.go`.
  - Bungie API: `clients/bungie/openapi.json` (unmodified upstream vendor spec — **do not edit directly**; put all Bungie customizations in `clients/bungie/overlay.yaml`, and update the upstream spec with `make sync-bungie-spec`).
  - **Note**: Most API changes should happen under `openapi/`.

### Specific Instructions

- **New Endpoints**: When adding a new endpoint in `openapi/paths/*.yaml` (and referencing it in `openapi/openapi.yaml`), define all standard response types (`200`/`201`/`204`, `400`, `401`, `404`, `500`), then run `make generate`.
- **Naming Conventions**: For schema fields like `id`, `url`, etc., add the `x-go-name` property to specify the Go struct field name (e.g., `ID`, `URL`).

## Cloud Run previews

The manually dispatched backend branch preview and its one-time GCP setup are documented in [`docs/backend-preview-setup.md`](docs/backend-preview-setup.md).

## Snapshot metrics rollout

Cloud Run defaults to reading snapshot stats from match history. Rollup-capable revisions maintain the current epoch on aggregate writes in either read mode.

1. Deploy the rollup-capable revision with `SNAPSHOT_METRICS_READS=false`. The default epoch is `v1`.
2. After traffic has moved and all requests and background writes on older revisions have finished, set `SNAPSHOT_METRICS_READS=true`. The first stats request for each character builds its rollup automatically.
3. If a rollback or import bypasses rollup updates, recover with a fresh `SNAPSHOT_METRICS_EPOCH`. Deploy all writers with the new epoch and reads disabled, then enable reads after the earlier writers drain.

## Tools & Libraries

- **[Gin](https://github.com/gin-gonic/gin)**: HTTP web framework.
- **[oapi-codegen](https://github.com/oapi-codegen/oapi-codegen)**: OpenAPI client and server code generator.
- **[Firebase Admin SDK](https://firebase.google.com/docs/admin/setup)**: For interacting with Firebase services.
- **[canonical-logger (`clog`)](https://github.com/Shannor/canonical-logger)**: Structured canonical wide-event logger built on standard library `log/slog`.

## Contributing

1. Create a new branch for your feature or fix.
2. Make your changes, ensuring you follow the project's coding standards.
3. Run `make generate` if you modified OpenAPI specs.
4. Run tests to ensure no regressions.
5. Submit a Pull Request.
