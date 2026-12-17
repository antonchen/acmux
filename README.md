# acmux

<div align="center">

**集中管理、分发 ACME 平台**

[English](README_en.md) | [功能特性](#功能特性) | [快速开始](#快速开始) | [证书分发](#证书分发) | [部署说明](#部署说明) | [参与贡献](#参与贡献)

</div>

---

## 功能特性

### 域名证书

- 服务端用 DNS-01 验证域名控制权，支持在同一订单中申请普通域名和通配符证书。
- 一份配置可选择多个 CA。各 CA 独立签发、续期、重试和发布。
- 服务端将证书链和私钥发布到本地目录，也可向多个远端存储上传加密归档。归档支持 OpenSSL 兼容格式和 age。

### IP 证书

- `acmux-client` 在目标主机生成并保存私钥，只向服务端提交证书签名请求（CSR）。服务端使用已登记的 CA 账户处理订单。
- 客户端写入 HTTP-01 验证文件、安装证书并运行本机钩子。安装后钩子失败时，客户端恢复原文件。

---

## 快速开始

### 1. 启动服务端

Docker Compose 默认使用 `antonhub/acmux:latest`。在 Linux amd64 主机上，从项目根目录执行以下命令。

```bash
install -m 0644 examples/compose.yaml compose.yaml
install -d -m 0700 data
install -m 0600 examples/config.yaml data/config.yaml
export ACMUX_API_TOKEN="$(openssl rand -hex 32)"
docker compose up -d
```

服务启动后，检查健康状态：

```bash
curl -fsS http://127.0.0.1:8080/healthz
```

### 2. 配置域名签发

1. 使用管理令牌 `ACMUX_API_TOKEN` 登录[本地管理界面](http://127.0.0.1:8080/)。浏览器在本地保存令牌，退出登录时清除。
2. 登记一个 DNS 账户和一个或多个 CA 账户。
3. 创建并启用证书配置。所有域名须属于同一可注册域名。服务端会为通配符补齐裸域名，并为每个选中的 CA 安排签发。

详见[管理接口](docs/design.md#5-https-接口)和[证书配置示例](docs/design.md#证书配置资源)。

### 3. 配置 IP 客户端

在服务端设置独立的 `client_token`（客户端令牌），并通过反向代理提供 HTTPS。将 [client.yaml](examples/client.yaml) 保存为 `~/.acmux-client.yaml`，填写服务端地址、客户端令牌、已登记的 CA 账户名和实际公网 IP。目标 Web 服务器须在公网 80 端口提供配置中 `http_webroot`（挑战文件根目录）下的 HTTP-01 验证文件。

运行 `acmux-client sync` 完成首次同步，之后可用 systemd 定时器定期执行。

## 证书分发

服务端默认将域名证书写入 `data/certs`，可通过 `local_storage` 更改目录。启动时，服务端会修复已启用实例中缺失或内容不符的文件，也可在“分发管理”中手动补写。

### 远端存储

1. 通过 `ACMUX_ARCHIVE_PASSWORD` 或[服务端配置](examples/config.yaml)中的 `archive.password` 设置单行强密码，然后重启服务。
2. 在“分发管理 → 存储”中新增存储，再到证书编辑页关联该存储。测试写入会在指定前缀下保留 `.acmux/write-test`。

更换密码后需重新分发。重新分发会覆盖同路径的对象，请先备份需要保留的归档。

### 在目标主机安装证书

在目标主机上安装[更新脚本](examples/update.sh)的私有副本。脚本仅支持默认的 OpenSSL 归档格式。

```bash
install -m 700 examples/update.sh /usr/local/sbin/acmux-update
```

在脚本顶部填写以下配置。建议两个地址都使用 HTTPS，避免客户端令牌明文传输。

| 配置项 | 内容 |
| --- | --- |
| `ACMUX_URL`、`ACMUX_CLIENT_TOKEN` | 服务端地址和客户端令牌 |
| `ARCHIVE_URL` | 包含存储前缀的下载根地址，如 `https://storage.example.org/certs` |
| `ARCHIVE_PASSWORD` | 与服务端 `archive.password` 一致的密码 |
| `CERT_LIST` | 配置名和 CA 别名，如 `CERT_LIST=('example.org letsencrypt')` |
| `CERT_DIR`、`CERT_OWNER` | 安装目录和文件属主 |

定时执行 `acmux-update`，或用 `acmux-update --force` 强制安装。脚本默认重载 Nginx，使用其他服务时请修改 `reload`。

若使用 `archive.encryption: age`，请运行 `age -d -o plain.tar archive.tar.age` 并按提示输入密码。

---

## 命令行参考

| 命令 | 用途 |
| --- | --- |
| `acmux-client sync [name]` | 恢复未完成的申请或安装，并按需换证 |
| `acmux-client issue <name>` | 主动申请指定 IP 证书 |
| `acmux-client status` | 查看本机证书和未完成的申请 |

客户端的 `--config PATH` 放在子命令前。

---

## 配置参考

| 文件或目录 | 默认位置 |
| --- | --- |
| 服务端配置 | 可执行文件旁的 `data/config.yaml` |
| 服务端数据库 | 可执行文件旁的 `data/acmux.db` |
| 域名证书目录 | 可执行文件旁的 `data/certs/<ca>/<name>/` |
| IP 客户端配置 | `~/.acmux-client.yaml` |

服务端配置文件按 `--config`、`ACMUX_CONFIG` 和默认路径的顺序选择。数据库、本地证书目录和备份含有明文私钥，应仅授权服务账户和相关运维人员访问。配置和运行细节见[设计规格](docs/design.md)与[内部流程](docs/workflow.md)。

---

## 服务端环境变量

服务端启动时读取 YAML，再用环境变量覆盖对应字段。未知的 `ACMUX_` 变量或显式空值会导致启动失败。时长须带单位，如 `15m` 或 `1h`。

| 环境变量 | YAML 字段 | 用途 | 默认值 |
| --- | --- | --- | --- |
| `ACMUX_CONFIG` | 无 | 配置文件路径，`--config` 优先 | 程序目录下的 `data/config.yaml` |
| `ACMUX_LISTEN` | `listen` | 监听地址 | `127.0.0.1:8080` |
| `ACMUX_DATABASE` | `database` | SQLite 数据库路径 | 程序目录下的 `data/acmux.db` |
| `ACMUX_API_TOKEN` | `api_token` | 管理令牌 | 必填 |
| `ACMUX_CLIENT_TOKEN` | `client_token` | 客户端令牌，须与管理令牌不同 | 未启用 |
| `ACMUX_IP_ORDER_TIMEOUT` | `ip_order_timeout` | IP 证书订单超时 | `15m` |
| `ACMUX_ARCHIVE_ENCRYPTION` | `archive.encryption` | 归档加密格式，可选 `openssl` 或 `age` | `openssl` |
| `ACMUX_ARCHIVE_PASSWORD` | `archive.password` | 归档加密密码，须为单行 | 使用远端存储时必填 |
| `ACMUX_SCHEDULER_DAILY_INTERVAL` | `scheduler.daily_interval` | 周期检查间隔 | `24h` |
| `ACMUX_SCHEDULER_RETRY_JITTER` | `scheduler.retry_jitter` | 重试随机延迟上限 | `1h` |
| `ACMUX_SCHEDULER_MAX_ATTEMPTS` | `scheduler.max_attempts` | 总尝试次数上限，含首次执行 | `7` |
| `ACMUX_SCHEDULER_PER_CA_CONCURRENCY` | `scheduler.per_ca_concurrency` | 每个 CA 的并发签发上限 | `1` |
| `ACMUX_RENEWAL_BEFORE_DAYS` | `renewal.before_days` | 提前续期天数 | `30` |
| `ACMUX_RENEWAL_FORCE_DAYS` | `renewal.force_days` | 强制续期提前天数 | `7` |
| `ACMUX_DNS_TIMEOUT` | `dns.timeout` | DNS 传播预检超时 | `10m` |

Webhook 仅从[服务端 YAML 配置](examples/config.yaml)读取。升级前请将 `ACMUX_WEBHOOK_URL` 的值移至 `webhook.url`，并从服务端环境中移除该变量。需要自定义请求体时，请在同一文件中设置 `webhook.body`。

---

## 部署说明

### Docker Compose

部署步骤见[快速开始](#快速开始)。请确认 [compose.yaml](examples/compose.yaml) 中的 `PUID` 和 `PGID` 与 `data/` 的属主和属组编号一致。

### Podman Quadlet

[acmux.container](examples/acmux.container) 包含普通用户部署步骤。先拉取 `docker.io/antonhub/acmux:latest`。它从独立环境文件加载令牌，并将服务端口发布到宿主机回环接口。

两种部署方式均将容器程序放在 `/app/acmux`，将配置、数据库及证书保存在 `/app/data`。远程访问时，请通过 HTTPS 反向代理转发整个站点。

---

## 参与贡献

开发管理界面时先启动本地服务端，再运行 `npm --prefix web run dev`。提交变更前，从项目根目录运行构建和检查。

```bash
npm --prefix web ci
npm --prefix web run typecheck
npm --prefix web run build
go build ./cmd/...
go vet ./...
go test ./...
```

### 版本发布

将 `main` 和指向该提交的版本标签一起推送，例如 `git push --atomic origin main v0.1.0`。CI 通过后会自动调用 Release，发布服务端镜像和包含 `acmux` 与 `acmux-client` 的压缩包。单独推送标签时，需手动运行 Release 并指定已有标签。

在仓库 Secrets 中设置 `DOCKERHUB_USERNAME`（Docker Hub 用户名）和 `DOCKERHUB_TOKEN`（有推送权限的令牌）。工作流将镜像推送到该用户的 `acmux` 仓库和 GHCR，只有正式版会更新 `latest`。

## 许可证

[MIT 许可证](LICENSE)
