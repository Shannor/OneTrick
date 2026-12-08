# One Trick Golang Backend

This server powers the One Trick Destiny 2 Application. It provides a RESTful API for the frontend application, interacting with the Bungie Destiny 2 API and storing data in Firebase.

## Project Layout

The project follows a clean architecture approach with a focus on separation of concerns:

- **`api/`**: Contains the OpenAPI specification (`openapi.json`) and generated server code (`api.gen.go`).
- **`clients/`**: Contains generated clients for external services, specifically the Bungie Destiny 2 API (`clients/bungie/`).
- **`services/`**: Contains the business logic of the application. Each service (e.g., `user`, `session`, `snapshot`) has its own directory.
- **`main.go`**: The entry point of the application.
- **`impl.go` and `handlers_*.go`** hold the server dependencies and resource-specific HTTP handlers.
- **`generator/`**: Tools for code generation.
- **`validator/`**: Validation logic.

## Getting Started

### Prerequisites

- Go 1.21+
- Make
- Access to the Firebase project (credentials required)

### Setup

1. **Install dependencies:**

    ```bash
    go mod tidy
    ```

2. **Generate API code:**
    If you make changes to `api/openapi.json` or `clients/bungie/overlay.yaml`, run:

    ```bash
    make generate
    ```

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

- The project uses **Firebase** as the main Database (Firestore).
- **Architecture**: API Layer -> Service Layer -> Data/DB Layer.
- **OpenAPI**:
  - One Trick API: `api/openapi.json` (Main API definition)
  - Bungie API: `clients/bungie/openapi.json` (Unmodified upstream vendor spec — **do not edit directly**; put all Bungie customizations in `clients/bungie/overlay.yaml`, and update the upstream spec with `make sync-bungie-spec`)
  - **Note**: Most API changes should happen in `api/openapi.json`.

### Specific Instructions

- **New Endpoints**: When adding a new endpoint in `api/openapi.json`, ensure you define all basic response types (200, 400, 401, 404, 500).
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
