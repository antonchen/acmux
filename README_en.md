# acmux

<div align="center">

**A platform for centralized ACME certificate management and distribution**

[简体中文](README.md) | [Features](#features) | [Quick Start](#quick-start) | [Distribution](#distribution) | [Deployment](#deployment) | [Contributing](#contributing)

</div>

---

## Features

### Domain certificates

- The server uses DNS-01 to prove domain control. A single order can include both regular and wildcard names.
- Select multiple CAs per configuration. Each CA issues, renews, retries, and publishes independently.
- The server publishes the chain and private key locally and can upload encrypted archives to multiple storage providers. Archive formats include an OpenSSL-compatible format and age.

### IP certificates

- `acmux-client` generates and keeps the private key on the target host. It sends a certificate signing request (CSR) to the server, which handles the order using a registered CA account.
- The client writes HTTP-01 challenge files, installs the certificate, and runs local hooks. If a post-install hook fails, it restores the previous files.

---

## Quick Start

### 1. Start the server

Docker Compose uses `antonhub/acmux:latest` by default. On a Linux amd64 host, run these commands from the project root.

```bash
install -m 0644 examples/compose.yaml compose.yaml
install -d -m 0700 data
install -m 0600 examples/config.yaml data/config.yaml
export ACMUX_API_TOKEN="$(openssl rand -hex 32)"
docker compose up -d
```

Once the server starts, check its health:

```bash
curl -fsS http://127.0.0.1:8080/healthz
```

### 2. Configure domain issuance

1. Sign in to the [local console](http://127.0.0.1:8080/) with `ACMUX_API_TOKEN`. The browser stores the token locally until you sign out.
2. Register a DNS account and one or more CA accounts.
3. Create and enable a certificate configuration. All names must share a registrable domain. The server adds the base name for each wildcard and schedules issuance for each selected CA.

See the [management API](docs/design.md#5-https-接口) and [certificate configuration examples](docs/design.md#证书配置资源).

### 3. Configure the IP client

Set a separate `client_token` on the server and expose it over HTTPS through a reverse proxy. Save [client.yaml](examples/client.yaml) as `~/.acmux-client.yaml` and enter the server address, client token, registered CA account name, and actual public IP. The target web server must serve HTTP-01 challenge files from the configured `http_webroot` on public port 80.

Run `acmux-client sync` once, then schedule it with a systemd timer.

## Distribution

The server writes domain certificates to `data/certs` by default. Set `local_storage` to change the directory. At startup, the server repairs missing or mismatched files for enabled instances. You can also republish them from the console.

### Remote storage

1. Set a strong single-line password using `ACMUX_ARCHIVE_PASSWORD` or `archive.password` in the [server configuration](examples/config.yaml), then restart the server.
2. Add storage under Publish → Storage and select it in the certificate editor. A test write leaves `.acmux/write-test` under the configured prefix.

After changing the password, back up any archives you want to keep, then republish. This overwrites objects at the same paths.

### Install certificates on target hosts

Install a private copy of the [update script](examples/update.sh) on the target host. It requires the default OpenSSL archive format.

```bash
install -m 700 examples/update.sh /usr/local/sbin/acmux-update
```

Configure these settings at the top of the script. Prefer HTTPS for both URLs. HTTP exposes the client token in transit.

| Setting | Value |
| --- | --- |
| `ACMUX_URL`, `ACMUX_CLIENT_TOKEN` | Server URL and client token |
| `ARCHIVE_URL` | Download base URL including the storage prefix, e.g. `https://storage.example.org/certs` |
| `ARCHIVE_PASSWORD` | Same password as `archive.password` on the server |
| `CERT_LIST` | Configuration name and CA alias, e.g. `CERT_LIST=('example.org letsencrypt')` |
| `CERT_DIR`, `CERT_OWNER` | Installation directory and file owner |

Schedule `acmux-update` or run `acmux-update --force` to reinstall. The script reloads Nginx by default. Edit `reload` for other services.

For `archive.encryption: age`, run `age -d -o plain.tar archive.tar.age` and enter the password when prompted.

---

## Command-Line Reference

| Command | Purpose |
| --- | --- |
| `acmux-client sync [name]` | Resume pending work and renew certificates as needed |
| `acmux-client issue <name>` | Request a certificate for the named IP configuration |
| `acmux-client status` | Show installed certificates and pending requests |

Place the client's `--config PATH` before the subcommand.

---

## Configuration Reference

| File or directory | Default location |
| --- | --- |
| Server configuration | `data/config.yaml` next to the executable |
| Server database | `data/acmux.db` next to the executable |
| Domain certificate directory | `data/certs/<ca>/<name>/` next to the executable |
| IP client configuration | `~/.acmux-client.yaml` |

The server selects its configuration file in this order: `--config`, `ACMUX_CONFIG`, then the default path. The database, local certificate directory, and backups contain plaintext private keys. Restrict access to the service account and authorized operators. See the [design specification](docs/design.md) and [internal workflows](docs/workflow.md) for configuration and runtime details.

---

## Server Environment Variables

At startup, environment variables override the corresponding YAML fields. Unknown `ACMUX_` variables and explicitly empty values prevent startup. Include units in durations, such as `15m` or `1h`.

| Environment variable | YAML field | Purpose | Default |
| --- | --- | --- | --- |
| `ACMUX_CONFIG` | None | Configuration path, overridden by `--config` | `data/config.yaml` beside the executable |
| `ACMUX_LISTEN` | `listen` | Listen address | `127.0.0.1:8080` |
| `ACMUX_DATABASE` | `database` | SQLite database path | `data/acmux.db` beside the executable |
| `ACMUX_API_TOKEN` | `api_token` | Admin token | Required |
| `ACMUX_CLIENT_TOKEN` | `client_token` | Client token, distinct from the admin token | Disabled |
| `ACMUX_IP_ORDER_TIMEOUT` | `ip_order_timeout` | IP certificate order timeout | `15m` |
| `ACMUX_ARCHIVE_ENCRYPTION` | `archive.encryption` | Archive format (`openssl` or `age`) | `openssl` |
| `ACMUX_ARCHIVE_PASSWORD` | `archive.password` | Single-line archive password | Required for remote storage |
| `ACMUX_SCHEDULER_DAILY_INTERVAL` | `scheduler.daily_interval` | Scheduled check interval | `24h` |
| `ACMUX_SCHEDULER_RETRY_JITTER` | `scheduler.retry_jitter` | Maximum random retry delay | `1h` |
| `ACMUX_SCHEDULER_MAX_ATTEMPTS` | `scheduler.max_attempts` | Maximum attempts including the first | `7` |
| `ACMUX_SCHEDULER_PER_CA_CONCURRENCY` | `scheduler.per_ca_concurrency` | Concurrent issuance limit per CA | `1` |
| `ACMUX_RENEWAL_BEFORE_DAYS` | `renewal.before_days` | Days before expiry to start renewal | `30` |
| `ACMUX_RENEWAL_FORCE_DAYS` | `renewal.force_days` | Days before expiry to force renewal | `7` |
| `ACMUX_DNS_TIMEOUT` | `dns.timeout` | DNS propagation precheck timeout | `10m` |

The server reads webhook settings only from the [YAML configuration](examples/config.yaml). Before upgrading, move the value of `ACMUX_WEBHOOK_URL` to `webhook.url` and remove the variable from the server environment. Set `webhook.body` in the same file to customize the request body.

---

## Deployment

### Docker Compose

Follow [Quick Start](#quick-start). Check that `PUID` and `PGID` in [compose.yaml](examples/compose.yaml) match the user and group IDs that own `data/`.

### Podman Quadlet

[acmux.container](examples/acmux.container) includes setup steps for a rootless user service. Pull `docker.io/antonhub/acmux:latest`. The service loads its token from a separate environment file and publishes the port on the host loopback interface.

Both deployments place the server at `/app/acmux` and keep its configuration, database, and certificates under `/app/data`. For remote access, proxy the entire site over HTTPS.

---

## Contributing

For console development, start the local server and run `npm --prefix web run dev`. Run the following checks from the project root before submitting changes.

```bash
npm --prefix web ci
npm --prefix web run typecheck
npm --prefix web run build
go build ./cmd/...
go vet ./...
go test ./...
```

### Releases

Push `main` and its version tag together with `git push --atomic origin main v0.1.0`. Once CI passes, it calls Release to publish the server image and archives containing both `acmux` and `acmux-client`. If you push only the tag, run Release manually with the existing tag.

Set the repository secrets `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` with push access. The workflow pushes images to the user's `acmux` repository on Docker Hub and to GHCR. Only stable releases update `latest`.

## License

[MIT License](LICENSE)
