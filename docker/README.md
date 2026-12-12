# Running Gallery in containers

## Independent backend image

Build from the backend repository with Docker and BuildKit.

```sh
docker build -t gallery-backend:local .
```

The pinned Go builder compiles the WebP encoder with CGO. The Debian 13
distroless runtime includes glibc, CA certificates, migrations, the server and
a small readiness probe. Go handles TLS. Both applications run as UID/GID
65532. The runtime images have no shell. Each repository has its own build
context. Caddy and the sibling checkout are only needed for local integration.

- The backend defaults to `APP_ENV=production`, `LISTEN_HOST=0.0.0.0`,
  `PORT=8080`, `MIGRATIONS_PATH=/app/migrations` and private local storage at
  `/data/photos`. Inject `DATABASE_URL` and a stable `JWT_SECRET` at runtime.
  Use `sslmode=verify-full` and mount a readable database CA file at the path
  configured by `PGSSLROOTCERT` or `sslrootcert`. Migrations run before serving.
- Mount a durable private volume at `/data/photos` for local media. An empty
  Docker named volume inherits directory ownership. Pre-create bind mounts
  with UID/GID 65532 and mode 0700. Never expose this directory through a web
  server. For shared object storage, use the [existing S3 settings](../README.md#media-and-storage).
  Keep `STORAGE_S3_DIRECT_UPLOADS=false` until all [provider checks](../README.md#verification-before-enabling) pass.
- Use a read-only root, drop capabilities and disable privilege escalation.
  Provide writable scratch space at `/tmp`. Budget at least the request limit
  multiplied by processing slots, plus headroom. Compose uses 128 MiB of
  tmpfs for one 50 MiB request. Allow memory for tmpfs and decoded images.
- Send same-origin `/api/*` requests directly to Go. Forward cookies,
  Authorization and cache headers. Allow the configured request size and
  processing time. Route other paths to Next.js. Configure trusted proxy
  CIDRs only for known immediate peers as described in the backend README.
- The image health check calls `/api/ready` and checks PostgreSQL. Use
  `/api/health` for process liveness. Neither probes object storage. Drain
  traffic before sending SIGTERM and allow 150 seconds before forced
  termination. The server allows 120 seconds for outstanding requests.
  Longer operations may be interrupted. Run maintenance commands by passing
  their arguments to the image entrypoint or using `exec` as below.

## Local HTTPS integration

Use a recent Docker Compose v2 or later, OpenSSL and sibling checkouts named
`gallery-backend` and `gallery-frontend`. Run these commands in the backend
repository. The non-secret files `docker/init.sql` and `docker/Caddyfile` must
be readable by the container users. Generate the ignored local file once,
or use [.env.compose.example](../.env.compose.example) as a template.

```sh
(
  set -euC
  umask 077
  for key in GALLERY_POSTGRES_PASSWORD GALLERY_DB_PASSWORD GALLERY_JWT_SECRET; do
    printf '%s=%s\n' "$key" "$(openssl rand -hex 32)"
  done > .env.compose
)
docker compose --env-file .env.compose config --quiet
docker compose --env-file .env.compose up --build --wait
docker compose --env-file .env.compose ps
docker compose --env-file .env.compose exec backend /app/server bootstrap-admin --email=admin@example.test
```

Use the interactive bootstrap once per new database. Keep the passwords and JWT
key stable across restarts. The SQL initializer creates the non-superuser
`gallery` database owner on first startup. Changing the environment file does
not rotate existing database passwords. Avoid sharing rendered Compose config,
container environment dumps or volume contents.

Only Caddy publishes a port, bound to loopback. To change it, set
`GALLERY_HTTPS_PORT` in `.env.compose` before startup. The default is 8443.
Compose runs the production Next.js build. Go uses `APP_ENV=development` with
CORS explicitly disabled for this same-origin test stack. The database
connection uses plaintext on the internal database network only. This Compose
file is for local integration, not deployment.

### Trust and test

Copy only the local public CA certificate. Keep the signing key in the private
Caddy volume. For browser tests, import the certificate into a dedicated test
profile and remove trust when finished. No host trust changes happen on startup.

```sh
docker compose --env-file .env.compose cp proxy:/data/caddy/pki/authorities/local/root.crt ./gallery-local-ca.crt
curl --fail --cacert ./gallery-local-ca.crt https://localhost:8443/api/ready
```

Open [admin login](https://localhost:8443/admin/login), create a draft roll,
upload JPEG and PNG files, then check previews, publication and hiding.
The browser continues using multipart. Caddy forwards the complete API path,
including media. PostgreSQL uses `pg_isready`, Go checks readiness and Next.js
checks `/robots.txt`. Caddy probes the frontend over local HTTPS.

```sh
docker compose --env-file .env.compose exec backend /app/server cleanup-storage
docker compose --env-file .env.compose exec backend /app/server reset-password --email=admin@example.test
docker compose --env-file .env.compose down
```

Ordinary shutdown keeps the PostgreSQL 18 volume at `/var/lib/postgresql`,
private media and the Caddy CA. Recreate with the same environment file and
project name. Deleting volumes destroys the test database, media and local CA.

## Verification and remaining risks

On 2026-12-12, the Linux amd64 checks covered both image builds, secure
session rotation, private media, JPEG and PNG processing, WebP widths, a failed
decode, non-root persistence after recreation, runtime settings, a database
outage and SIGTERM with active requests. Other architectures, external database
TLS connections and S3-compatible providers still require target testing.

Trivy 0.76.1 reported no secrets in the four images. The scan used the
2026-12-12 database. Counts are scanner findings and can include multiple
packages for the same advisory.

| Image | Critical | High | Medium | Low | Unknown |
|---|---:|---:|---:|---:|---:|
| Go runtime | 0 | 0 | 0 | 8 | 4 |
| Next.js runtime | 0 | 0 | 25 | 12 | 3 |
| Local Caddy | 0 | 10 | 18 | 10 | 9 |
| Local PostgreSQL | 1 | 25 | 31 | 3 | 6 |

The PostgreSQL critical finding, CVE-2025-68121, was reported in the Go
runtime of the bundled `gosu` helper. Compose starts as `postgres` directly.
The Caddy findings include Alpine packages and Go libraries. Keep these
services isolated to local testing. Review newer upstream digests and rescan
before use. No findings were suppressed. Application dependency checks
reported no reachable Go vulnerabilities and no npm advisories.

To repeat the application scans, build each image from its own checkout and
run the following with an up-to-date Trivy database.

```sh
trivy image --scanners vuln,secret gallery-backend:local
trivy image --scanners vuln,secret gallery-frontend:local
trivy config --misconfig-scanners dockerfile .
```
