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
# Start PostgreSQL
docker run --rm -d --name gallery-db -p 5432:5432 \
  -e POSTGRES_USER=gallery \
  -e POSTGRES_PASSWORD=gallery \
  -e POSTGRES_DB=gallery \
  postgres:16-alpine

# Backend
cd backend
export DATABASE_URL="postgres://gallery:gallery@localhost:5432/gallery?sslmode=disable"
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

# Use a disposable PostgreSQL database with schema creation and pgcrypto privileges.
# The database integration tests skip when TEST_DATABASE_URL is unset.
(cd backend && TEST_DATABASE_URL="postgres://gallery:gallery@localhost:5432/gallery?sslmode=disable" go test -race -count=1 ./internal/api)
```

## API

### Public

| Method | Path | Description |
|--------|------|-------------|
| GET | `/api/health` | Health check |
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

All configuration via environment variables. See `backend/.env.example` for the full list.

| Variable | Required | Default | Description |
|----------|----------|---------|-------------|
| `DATABASE_URL` | Yes | — | PostgreSQL connection string |
| `JWT_SECRET` | Yes | — | At least 32 random bytes encoded as hex. Generate once with `openssl rand -hex 32`. |
| `TRUSTED_PROXY_CIDRS` | No | Empty | Comma-separated direct proxy subnet CIDRs. Empty ignores all forwarded IPs. |
| `STORAGE_TYPE` | No | `local` | `local` or `s3` |
| `STORAGE_LOCAL_PATH` | No | `./data/photos` | Local storage path |
| `PORT` | No | `8080` | Backend port |

### Media and storage

For EC2 Auto Scaling, use the same private bucket and database on all instances. Set `STORAGE_TYPE=s3`, `STORAGE_S3_BUCKET` and `STORAGE_S3_REGION`. Enable S3 Block Public Access and grant the instance role GetObject, PutObject and DeleteObject on the gallery's `photos/*` objects. Leave static credentials and the custom endpoint unset on EC2. The AWS SDK uses its default credential chain when both optional S3 credential fields are empty.

Remove any old public bucket grants, static file aliases and reverse-proxy rules exposing `/media/`. The server no longer uses `STORAGE_S3_PUBLIC`. Local storage is for single-instance development. Keep it outside any web root. Route `/api/*` to the Go server and deploy the updated admin UI together with it.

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

### Authentication on EC2

Use the same persistent `JWT_SECRET` and RDS PostgreSQL writer on every instance. Startup rejects malformed, short or highly repetitive keys. Access and refresh signatures use separately derived keys. Keep instance clocks synchronized. Serve the application over HTTPS so the browser sends the Secure, HttpOnly, SameSite=Strict cookie.

Migration `007_auth_state` runs on startup and adds `auth_sessions` and `auth_rate_limits`. Drain old app instances during cutover. The new token format requires signing in again, and old instances still expose the old authentication endpoints. The down migration drops both tables and discards sessions and counters.

For an ALB connected directly to EC2, restrict inbound application traffic to the ALB security group. Set `TRUSTED_PROXY_CIDRS` to the actual ALB subnet CIDRs, for example `10.0.1.0/24,10.0.2.0/24`. Keep [ALB forwarding in append mode](https://docs.aws.amazon.com/elasticloadbalancing/latest/application/x-forwarded-headers.html). Only the last address appended by a trusted direct peer is used. Missing or invalid values fall back to the socket peer. Without this configuration, clients behind the ALB share its IP limits.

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
