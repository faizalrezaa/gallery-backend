# Gallery backend

The Go HTTP API for Film Gallery. It stores rolls, photos, collections, site settings, and administrator sessions in PostgreSQL. The API processes uploads, manages private media in local or S3-compatible storage, and serves public variants only when the photo and roll are visible.

[Gallery frontend](https://github.com/faizalrezaa/gallery-frontend) · [AWS architecture and deployment](https://github.com/faizalrezaa/gallery-infrastructure)

## Local development

Use Go 1.26.1 or later, a C compiler with CGO for WebP encoding, OpenSSL, and a local PostgreSQL 16+ database owned by a dedicated login role. Copy [the development environment example](.env.example) to `.env`, set `DATABASE_URL` for that local database, and generate a stable `JWT_SECRET` with `openssl rand -hex 32`. The example defaults to loopback and private local media storage.

```sh
go run ./cmd/server bootstrap-admin --email=admin@example.test
go run ./cmd/server
```

The bootstrap command applies migrations and prompts for the initial administrator password. Run it once per new database. Check [liveness](http://127.0.0.1:8080/api/health) and [readiness](http://127.0.0.1:8080/api/ready), then start the frontend. For a containerized PostgreSQL and local HTTPS setup, see the [container guide](docker/README.md).

## API and administration

| Surface | Routes and behavior |
| --- | --- |
| Public gallery | `/api/photos`, `/api/rolls`, and `/api/collections` list content and expose detail routes by slug. `/api/site` serves public settings. |
| Media | `/api/media/{id}/{variant}` checks current visibility before serving a WebP variant. Authenticated `/api/admin/media/{id}/{variant}` also supports original downloads. |
| Authentication | `/api/auth` handles login, refresh, logout, and password changes. Short-lived bearer tokens are backed by PostgreSQL sessions with rotating HttpOnly refresh cookies and shared rate limits. |
| Administration | `/api/admin` requires authentication for roll, photo, and collection management, uploads, stats, and settings. |
| Health | `/api/health` checks process liveness. `/api/ready` checks PostgreSQL connectivity and returns 503 during drain or database failure. |

See the [router](internal/api/router.go) for methods and paths. The private `reset-password --email=admin@example.test` CLI prompts for a new password and invalidates existing sessions. Administrator passwords require at least 15 Unicode characters and must fit within bcrypt's 72-byte limit.

## Runtime configuration

Set `APP_ENV=production` in the service environment to skip `.env` loading. Inject secrets at runtime and use the same JWT signing key, writable database, and persistent media store on every replica. See [the environment example](.env.example) for the full set of options.

| Setting | Deployment behavior |
| --- | --- |
| `DATABASE_URL` | Production requires PostgreSQL with `sslmode=verify-full`, the certificate hostname, and a trusted CA supplied through `sslrootcert` or `PGSSLROOTCERT`. Migrations run before serving. |
| `JWT_SECRET` | At least 32 random bytes encoded as hex. Changing it invalidates existing tokens. |
| `TRUSTED_PROXY_CIDRS` | Set only for immediate proxies that append the real client address. An empty list uses the socket peer address. |
| `CORS_ALLOWED_ORIGINS` | Leave empty for same-origin deployment and route `/api/*` directly to Go. The process listens on port 8080 by default. |
| `DB_MAX_OPEN_CONNS` | Defaults to 10 per process. Size the database for peak replica and rollout concurrency. |

The backend allows up to 120 seconds for active requests on SIGTERM. Drain the upstream route before stopping the process and allow enough time for upload processing.

### Media and storage

- Use a durable, access-restricted `STORAGE_LOCAL_PATH` with `STORAGE_TYPE=local`. For shared storage, set `STORAGE_TYPE=s3`, `STORAGE_S3_BUCKET`, and `STORAGE_S3_REGION`. Keep the bucket private. Use the SDK credential chain or inject both storage credential variables if the provider requires them. Custom production endpoints must use HTTPS.
- Multipart accepts JPEG and PNG. It validates byte and pixel limits, applies EXIF orientation, and generates 400, 1200, and 2400 px WebP variants and a BlurHash by default. The default limits are 50 MiB per request, 20 MiB per file, five files per request, and one active upload request per process. Allocate writable scratch space and allow time for processing upstream.
- PostgreSQL tracks retryable object cleanup after deletes and incomplete uploads. Run `./server cleanup-storage` with the service's database and storage settings to process due work on an idle deployment. Drain outstanding cleanup records before switching storage or rolling back the related migrations.

### Optional direct uploads

`STORAGE_S3_DIRECT_UPLOADS` defaults to `false` and requires S3-compatible storage when enabled. The admin API reserves a private object, then the browser PUTs the file with a short-lived signature bound to its size and content type. Authenticated completion verifies the SHA-256 digest and runs the same image processor before creating a gallery record. Media reads continue through the API.

#### Verification before enabling

Use a private test bucket and scoped credentials. Set `TEST_S3_UPLOAD_BUCKET` and the target S3 settings, then run the opt-in size and content-type test.

```sh
go test -tags s3integration -count=1 ./internal/storage -run '^TestProviderUploadConstraints$'
```

Check anonymous access denial, browser CORS and a raw PUT from the intended origin, completion, and draft or hidden media behavior. Serve the browser over HTTPS or a secure local context for Web Crypto. Keep signed URLs out of logs and leave direct uploads off until those checks pass on the target provider.

## Build and CI

```sh
go build -o server ./cmd/server
go vet ./...
go test ./...
docker build -t gallery-backend:local .
```

For PostgreSQL integration tests, set `TEST_DATABASE_URL` to a disposable database with schema creation privileges. Install `pgcrypto` in `public` once before running `go test -race -count=1 ./...`. Database-dependent tests skip when the variable is unset.

The Docker image runs as a non-root user on distroless Debian, includes migrations, and probes `/api/ready`. GitHub Actions runs Go checks, builds and scans the image, and publishes an immutable commit-SHA tag to ECR from `main`. See the [container guide](docker/README.md) for mount settings and recorded local integration checks.

## Provenance and license

Separated from [Film Gallery](https://github.com/NeoRecasata/film-gallery) at commit `d7b59e84b874d1e7c9305056662ee3948212bbfb`. Git history retains upstream attribution. The source README declares MIT. See [LICENSE](LICENSE) for the outstanding license notice verification.
