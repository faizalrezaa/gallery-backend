# Film Gallery

A self-hosted photo gallery built for film photographers. Organize your scans by roll, curate collections, and share your work through a minimal dark-themed gallery.

## Screenshots

**Public gallery** — Masonry grid with dark background, letting the photos speak for themselves.

![Public gallery with masonry grid layout](screenshots/gallery.png)

**Admin dashboard** — Overview of rolls, photos, collections, and storage usage.

![Admin dashboard](screenshots/admin-dashboard.png)

**Roll management** — Organize uploads by roll with shared metadata (camera, film stock, location).

![Rolls view with cover photos and metadata](screenshots/admin-rolls.png)

**Roll detail** — Edit roll metadata and manage individual photos. Per-photo visibility and metadata overrides.

![Roll detail with metadata form and photo grid](screenshots/admin-roll-detail.png)

## Features

- **Roll-based organization** — Upload photos by roll, just like you shoot. Each roll carries shared metadata (camera, film stock, lens, location, date) that individual photos inherit.
- **Masonry grid gallery** with fullscreen lightbox, keyboard/swipe navigation, and film metadata overlay
- **Collections** — Curate photos from any roll into themed sets
- **Per-photo overrides** — Override roll metadata on individual frames when needed
- **Visibility control** — Publish/draft rolls and hide individual photos within a roll
- **Automatic image processing** — Three WebP variants (400px, 1200px, 2400px) with BlurHash placeholders
- **Pluggable storage** — Local filesystem or any S3-compatible service (AWS, Cloudflare R2, MinIO)
- **Single-user** — One photographer per instance

## Architecture

### System Overview

```mermaid
graph TB
    Browser["Browser"]

    subgraph Frontend["Frontend (SvelteKit :5173)"]
        SSR["SSR Load Functions"]
        Client["Client-Side App"]
    end

    subgraph Backend["Backend (Go :8080)"]
        Router["chi Router"]
        Auth["Auth Middleware<br/>JWT Validation"]
        Handlers["API Handlers"]
        Media["Media Processor<br/>WebP + BlurHash"]
    end

    DB[(PostgreSQL)]

    subgraph Storage["Storage (pluggable)"]
        Local["Local Filesystem"]
        S3["S3-Compatible"]
    end

    Browser -->|"HTTP"| Client
    Client -->|"/api/*"| Router
    SSR -->|"API_URL"| Router
    Router --> Auth
    Auth --> DB
    Router --> Handlers
    Handlers --> DB
    Handlers --> Media
    Media --> Storage
    Handlers -->|"Authorized media reads"| Storage
```

### Data Model

```mermaid
erDiagram
    USERS {
        uuid id PK
        string email UK
        string password_hash
        int token_version
    }

    AUTH_SESSIONS {
        string id PK
        uuid user_id FK
        bytea refresh_hash
        timestamptz expires_at
    }

    AUTH_RATE_LIMITS {
        string bucket PK
        int attempts
        timestamptz expires_at
    }

    STORAGE_CLEANUP {
        uuid photo_id PK
        textArray object_keys
        timestamptz retry_at
        int attempts
    }

    ROLLS {
        uuid id PK
        string title
        string slug UK
        string camera
        string film_stock
        string lens
        string location
        date shot_at
        bool published
        uuid cover_photo_id FK
        int sort_order
    }

    PHOTOS {
        uuid id PK
        string title
        string slug UK
        uuid roll_id FK
        string camera
        string film_stock
        string lens
        string location
        bool hidden
        bool featured
        jsonb variants
        int width
        int height
        string blurhash
        int sort_order
    }

    COLLECTIONS {
        uuid id PK
        string title
        string slug UK
        string description
        uuid cover_photo FK
        int sort_order
    }

    COLLECTION_PHOTOS {
        uuid collection_id FK
        uuid photo_id FK
        int sort_order
    }

    SITE_SETTINGS {
        string key PK
        jsonb value
    }

    USERS ||--o{ AUTH_SESSIONS : "has"
    ROLLS ||--o{ PHOTOS : "contains"
    ROLLS ||--o| PHOTOS : "cover"
    COLLECTIONS ||--o| PHOTOS : "cover"
    COLLECTIONS ||--o{ COLLECTION_PHOTOS : ""
    PHOTOS ||--o{ COLLECTION_PHOTOS : ""
```

### Image Upload Pipeline

```mermaid
flowchart LR
    Upload["Multipart upload"] --> Limits["Check byte and file limits"]
    Limits --> Header["Validate JPEG or PNG header and pixel limits"]
    Header --> Decode["Decode image"]
    Decode --> Orient["Auto-Orient<br/>(EXIF)"]
    Orient --> Resize["Generate Variants"]

    Resize --> Thumb["Thumb<br/>400px WebP"]
    Resize --> Medium["Medium<br/>1200px WebP"]
    Resize --> Full["Full<br/>2400px WebP"]

    Thumb --> Hash["Compute<br/>BlurHash"]

    Thumb --> Store["Store via<br/>Storage Interface"]
    Medium --> Store
    Full --> Store
    Hash --> DB["Save Metadata<br/>to PostgreSQL"]
    Store --> DB
```

### Auth Flow

```mermaid
flowchart TB
    subgraph Setup["First-Run Setup"]
        S1["Private bootstrap-admin CLI"] --> S2["Admin account created"]
    end

    subgraph Login["Login"]
        L1["POST /api/auth/login"] --> L2["Access token in response body"]
        L1 --> L3["Refresh token in httpOnly cookie"]
        L2 --> L4["Stored in memory<br/>(not localStorage)"]
    end

    subgraph Request["Authenticated Request"]
        R1["Request + Bearer token"] --> R2{Token and session valid?}
        R2 -->|Yes| R3["200 OK"]
        R2 -->|Expired| R4["401 Unauthorized"]
        R4 --> R5["POST /api/auth/refresh<br/>+ cookie"]
        R5 --> R6["Rotate refresh cookie and issue access token"]
        R6 --> R7["Retry original request"]
    end

    subgraph Revoke["Session Revocation"]
        V1["POST /api/auth/change-password"] --> V2["Increment token_version"]
        V2 --> V3["All access and refresh tokens invalidated"]
        V4["POST /api/auth/logout"] --> V5["Delete current session"]
    end

    Setup --> Login
    Login --> Request
```

### Request Flow (Public Page)

```mermaid
flowchart LR
    B["Browser"] -->|"GET /rolls/my-roll"| S["SvelteKit SSR"]
    S -->|"GET /api/rolls/my-roll"| A["Go Backend"]
    A -->|"Query photos"| DB[(PostgreSQL)]
    DB -->|"Roll + photos"| A
    A -->|"JSON with public variant URLs"| S
    S -->|"Rendered HTML"| B
    B -->|"GET /api/media/id/thumb"| A
    A -->|"Check publication and visibility"| DB
    A -->|"Read allowed variant"| St["Private storage"]
    St -->|"WebP stream"| A
    A -->|"WebP stream"| B
```

## Tech Stack

| Layer | Technology |
|-------|-----------|
| Backend | Go, chi, PostgreSQL, golang-migrate |
| Frontend | SvelteKit, Svelte 5, TypeScript, Tailwind CSS v4 |
| Image Processing | disintegration/imaging, chai2010/webp, go-blurhash |
| Storage | Local filesystem or S3-compatible |
| Auth | JWT (access + refresh tokens), bcrypt |

## Getting Started

### Prerequisites

- Go 1.26.1+ (with CGO enabled)
- Node.js 22.18+ (including native TypeScript support for the auth tests)
- PostgreSQL 16 (or Docker)

### Development Setup

```bash
# Disposable development database, accessible only on loopback
export POSTGRES_PASSWORD="$(openssl rand -hex 24)"
docker run --rm -d --name gallery-db -p 127.0.0.1:5432:5432 \
  -e POSTGRES_USER=gallery \
  -e POSTGRES_PASSWORD \
  -e POSTGRES_DB=gallery \
  postgres:16-alpine

# Backend
cd backend
export APP_ENV=development
export DATABASE_URL="postgres://gallery:${POSTGRES_PASSWORD}@127.0.0.1:5432/gallery?sslmode=disable"
export JWT_SECRET="$(openssl rand -hex 32)"
# Run once on a new database. The CLI applies migrations and prompts privately.
go run ./cmd/server bootstrap-admin --email=your@email.com
go run ./cmd/server
# → http://localhost:8080

# Frontend (separate terminal)
cd frontend
npm install
npm run dev
# → http://localhost:5173 (proxies API to :8080)
```

Visit `http://localhost:5173/admin/login` to sign in. Bootstrap refuses to add a second user, including when two commands run concurrently.

### Running Tests

```bash
(cd backend && go test ./...)
(cd frontend && npm run check && node tests/auth.test.mjs && node tests/media.test.mjs)

# From the project root, with the disposable development database above.
# Tests need schema creation and pgcrypto privileges. Integration tests skip
# when TEST_DATABASE_URL is unset.
(cd backend && TEST_DATABASE_URL="postgres://gallery:${POSTGRES_PASSWORD}@127.0.0.1:5432/gallery?sslmode=disable" go test -race -count=1 ./...)
```

## API

### Public

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/health` | Process liveness |
| GET | `/api/ready` | Database readiness and drain state |
| GET | `/api/photos` | List visible photos (cursor pagination) |
| GET | `/api/photos/:slug` | Get photo with resolved metadata |
| GET | `/api/media/:id/:variant` | Read a published, visible WebP variant |
| GET | `/api/rolls` | List published rolls |
| GET | `/api/rolls/:slug` | Get roll with visible photos |
| GET | `/api/collections` | List collections |
| GET | `/api/collections/:slug` | Get collection with photos |
| GET | `/api/site` | Site settings |

### Auth

| Method | Path | Description |
|--------|------|-------------|
| POST | `/api/auth/login` | Log in |
| POST | `/api/auth/refresh` | Rotate the refresh cookie and issue a new access token |
| POST | `/api/auth/logout` | Log out |
| POST | `/api/auth/change-password` | Change password |

### Admin (JWT required)

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/admin/stats` | Dashboard stats |
| GET | `/api/admin/rolls` | List all rolls |
| GET | `/api/admin/rolls/:id` | Get roll with all photos |
| POST | `/api/admin/rolls` | Create roll |
| PATCH | `/api/admin/rolls/:id` | Update roll |
| DELETE | `/api/admin/rolls/:id` | Delete roll and photos |
| POST | `/api/admin/rolls/:id/photos` | Upload photos to roll |
| POST | `/api/admin/rolls/:id/photos/reorder` | Reorder photos |
| GET | `/api/admin/photos` | List all photos |
| GET | `/api/admin/media/:id/:variant` | Read any variant or download the original |
| GET | `/api/admin/collections` | List collections with private covers and counts |
| PATCH | `/api/admin/photos/:id` | Update photo |
| DELETE | `/api/admin/photos/:id` | Delete photo |
| POST | `/api/admin/collections` | Create collection |
| PATCH | `/api/admin/collections/:id` | Update collection |
| DELETE | `/api/admin/collections/:id` | Delete collection |
| PUT | `/api/admin/collections/:id/photos` | Set collection photos |
| PATCH | `/api/admin/settings` | Update site settings |

## Configuration

The server and CLI read process environment variables. Set **`APP_ENV=production` in the service environment** before startup. Production skips `.env` loading. Development is the default and accepts a local `.env` file. See [the development example](backend/.env.example).

Inject `DATABASE_URL`, `JWT_SECRET` and any storage credentials through your runtime's secret management mechanism. Keep them out of command lines, logs and source control. Restart processes after changing injected secrets. Coordinate JWT key changes across the deployment because rotation invalidates existing tokens.

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `DATABASE_URL` | Yes | — | PostgreSQL connection string |
| `JWT_SECRET` | Yes | — | At least 32 random bytes encoded as hex. Generate once with `openssl rand -hex 32`. |
| `TRUSTED_PROXY_CIDRS` | No | Empty | Comma-separated direct proxy subnet CIDRs. Empty ignores all forwarded IPs. |
| `STORAGE_TYPE` | No | `local` | `local` or `s3` |
| `STORAGE_LOCAL_PATH` | No | `./data/photos` | Local storage path |
| `LISTEN_HOST` | No | `127.0.0.1` in development, `0.0.0.0` in production | Bind IP. Restrict network access to the intended proxy or use loopback for a local proxy. |
| `PORT` | No | `8080` | Backend port |
| `CORS_ALLOWED_ORIGINS` | No | Empty in production | Comma-separated exact origins. Development defaults to localhost ports 5173 and 3000. |
| `DB_MAX_OPEN_CONNS` | No | `10` | Maximum open PostgreSQL connections per process |
| `DB_MAX_IDLE_CONNS` | No | `5` | Idle connections, between zero and the open limit |
| `DB_CONN_MAX_LIFETIME` | No | `30m` | Maximum connection lifetime |
| `DB_CONN_MAX_IDLE_TIME` | No | `5m` | Maximum idle duration |

### Production and deployment readiness

**Database.** Production requires a TCP connection with `sslmode=verify-full`. Connect to the hostname on the database certificate. Supply the trusted CA bundle through the connection parameter `sslrootcert=/etc/gallery/trusted-ca.pem` or the process variable `PGSSLROOTCERT`. Mount it read-only and keep it current. An example without embedded credentials is `postgres://db.example.org/gallery?sslmode=verify-full&sslrootcert=/etc/gallery/trusted-ca.pem`. Supply credentials securely at runtime. The server checks connectivity on startup with a ten-second timeout.

Budget for the maximum number of simultaneous processes, including rolling deployments, multiplied by `DB_MAX_OPEN_CONNS`. Leave headroom for administration and other clients. Migrations borrow a connection from the pool and release it before serving. All instances must use the same writable PostgreSQL database, persistent media store and JWT key. Sessions, throttling and cleanup records are shared through PostgreSQL. Temporary upload files and processing slots are local to each process.

**Routing.** Terminate HTTPS at a trusted proxy. Route `/api/*` to the backend on the same origin as the frontend. Set the frontend's server-side `API_URL` to a reachable backend address. Leave `CORS_ALLOWED_ORIGINS` empty for same-origin access. For credentialed cross-origin clients, specify exact HTTPS origins with optional ports, without paths or wildcards. The refresh cookie remains SameSite=Strict, so keep browser authentication on the same site.

Set `TRUSTED_PROXY_CIDRS` only for immediate proxies that append the actual client address to `X-Forwarded-For`. The server uses only the final entry from a trusted peer. Otherwise it uses the socket address. Request logs use standard error and include method, route template, status, resolved client IP and duration. Restrict access to logs containing client addresses.

**Limits and shutdown.** The server uses a 5-second header deadline, 32 KiB header limit, 30-second standard read and write deadlines and a 120-second keep-alive idle timeout. JSON bodies are limited to 1 MiB, or 8 KiB for authentication. Multipart requests have a two-minute read deadline and extended per-file write deadlines. Media streaming renews its deadline as data flows. Configure upstream timeouts for the longest expected interval without response bytes, including image processing.

Use `GET /api/health` for process liveness. `GET /api/ready` checks the database with a two-second context and returns 503 during draining or when the check fails. Neither endpoint probes object storage. On SIGTERM or SIGINT the server marks itself draining, stops accepting new connections, and gives active requests up to 120 seconds before forced closure. Drain traffic upstream before termination and allow the process enough time to exit. Long transfers can be interrupted at the deadline.

See [AWS deployment notes](docs/aws-deployment.md) for the target environment.

### Media and storage

Keep all media private at the storage layer. Only the backend should expose authorized reads. Remove public bucket grants, static file aliases and legacy reverse-proxy rules exposing `/media/`. The application does not change bucket policies or filesystem permissions on existing directories.

- **Single instance.** Private local storage is supported in production. Use a durable, access-restricted `STORAGE_LOCAL_PATH` outside the web root.
- **Multiple instances.** Use shared persistent storage. For S3-compatible storage, set `STORAGE_TYPE=s3`, `STORAGE_S3_BUCKET` and `STORAGE_S3_REGION`. An optional `STORAGE_S3_ENDPOINT` supports custom providers over HTTPS in production. Inject both `STORAGE_S3_ACCESS_KEY` and `STORAGE_S3_SECRET_KEY` when required or omit both to use the SDK default credential chain.

Public media URLs use a photo ID and one of `thumb`, `medium` or `full`. Every read checks the current photo and roll. Public covers additionally require membership in the roll or collection. Admin previews use authenticated requests and temporary browser object URLs. Private responses carry `Cache-Control: private, no-store`. Only the authenticated `original` endpoint serves original files, including existing TIFFs, as attachments.

Public URL generation is separate from private access. A future CDN policy must restrict delivery to published variants and handle visibility changes. The current storage prefix contains originals and private variants too.

| Upload setting | Default | Meaning |
|---|---:|---|
| `UPLOAD_MAX_REQUEST_MB` | 50 | MiB for the whole multipart request, including overhead |
| `UPLOAD_MAX_FILE_MB` | 20 | MiB per file |
| `UPLOAD_MAX_FILES` | 5 | Files per request |
| `IMAGE_MAX_WIDTH` | 8000 | Pixels |
| `IMAGE_MAX_HEIGHT` | 8000 | Pixels |
| `IMAGE_MAX_PIXELS` | 24000000 | Total pixels per image |
| `IMAGE_MAX_CONCURRENT` | 1 | Concurrent upload requests per backend process |

Limits must be positive integers within the startup validation ranges. The file limit cannot exceed the request limit. Only JPEG and PNG uploads with matching extensions are accepted. Size and count violations reject the request with HTTP 413 before saving photos. Other file errors appear in the per-file `failed` list. Busy instances return HTTP 429 with `Retry-After`. Allow temporary disk space for one request per slot and memory for decoding, orientation and resizing. Files within a request are processed sequentially.

### Storage recovery

Migration `008_storage_cleanup` adds a durable cleanup table and a photo deletion trigger that also handles roll cascades. The uploader reserves keys before writing, then holds a row lock until the photo insert and reservation removal commit together. A crash leaves the reservation eligible for cleanup after ten minutes. Other instances skip locked rows. Failed deletes retry with exponential backoff from one to 64 minutes.

Uploads and deletions process small batches of due jobs synchronously. On an idle system or after a large deletion, run the following command with the same database and storage configuration as the server. It processes up to 100 due photos in one invocation.

```bash
./server cleanup-storage
```

Check `SELECT count(*), min(retry_at) FROM storage_cleanup;` for outstanding work. Drain pending records before rolling back migration 008 or changing storage backends. Rollback drops the recovery records. Objects orphaned before the migration require separate inventory and review.

### Authentication

Use the same persistent `JWT_SECRET` and PostgreSQL writer on every instance. Startup rejects malformed, short or highly repetitive keys. Access and refresh signatures use separately derived keys. Keep instance clocks synchronized. Serve the application over HTTPS so the browser sends the Secure, HttpOnly, SameSite=Strict cookie.

Migration `007_auth_state` runs on startup and adds `auth_sessions` and `auth_rate_limits`. Drain old app instances during cutover. The new token format requires signing in again, and old instances still expose the old authentication endpoints. The down migration drops both tables and discards sessions and counters.

Access tokens last 15 minutes. Each successful refresh replaces the single-use cookie for another seven days. PostgreSQL stores a hash of the current refresh ID. Concurrent redemption has one winner. Rejected duplicates leave the current session and cookie intact. Logout revokes the session. Password changes and resets invalidate all sessions through the user token version. Expiry takes effect immediately. Login and refresh requests occasionally delete bounded batches of expired rows.

| Operation | Shared fixed-window limit |
|---|---|
| Login | 10 requests per IP per 15 minutes |
| Login failures | 5 per account and IP per 15 minutes. After 5 account-wide attempts, each IP is limited to 2 in its window. A successful login resets the account counter and that account/IP counter. |
| Refresh | 30 requests per IP per minute |
| Password change | 5 requests per authenticated user per 15 minutes |

Throttled responses return HTTP 429 with `Retry-After` in seconds. Attempts reserve capacity before password verification. The account limit tightens independent IP budgets so one source cannot lock every other source out.

## Password Recovery

Bootstrap, password changes and resets require at least 15 Unicode characters, up to bcrypt's 72-byte limit. Blank passwords are rejected. Existing password hashes continue to work. Reset any weak existing password using the private terminal prompt.

```bash
./server reset-password --email=your@email.com
```

## License

MIT
