# acmux 设计规格

本文定义系统边界、模块、数据模型、接口、配置与文件格式。[项目内部流程](./workflow.md)定义运行时调用顺序、状态转换、事务提交点和故障恢复。两份文档共同描述从空目录新建的系统。

## 1. 范围与部署

服务端 `acmux` 集中管理证书颁发机构（CA）账户、自动证书管理环境（ACME）订单、续期、失败重试和分发。域名证书由服务端独立签发并发布，目标主机可用普通脚本拉取。`acmux-client` 是 **IP 证书专用客户端**，负责本机密钥、签发请求、HTTP-01 文件、证书安装和本机钩子（Hook）。两个程序用 Go 实现，面向 Linux，独立构建和部署。

| 决策 | 域名证书 | IP 证书 |
| --- | --- | --- |
| 申请对象 | 普通域名、通配符，可同单 | 客户端能部署验证文件的公网 IPv4 或 IPv6，可同单 |
| 证书私钥和证书签名请求（CSR） | 服务端生成 | 客户端生成，仅提交 CSR |
| 控制权验证 | 服务端批量部署 DNS-01 | 客户端部署 HTTP-01 文件，服务端通知 CA |
| 签发结果 | 服务端以明文 PEM 保存证书链和私钥 | 证书链和私钥仅在客户端持久化 |
| 续期与重试 | 服务端仅为首次自动续期按 CA 错峰，SQLite 保存任务 | 客户端根据本机有效期和失败结果发起请求 |
| 交付 | 服务端固定写入本地，可另选多个远端存储，主机脚本独立拉取 | 服务端从内存返回 PEM 链，客户端确认接收后释放 |

一份配置只包含一种标识类型。需要同时覆盖域名和 IP 时分别建证，避免两种私钥归属混在同一订单中。ACME 账户签名密钥始终位于服务端，与每张证书的私钥分开管理。

```text
WebUI ──HTTPS──> /v1/certs ──> SQLite 域名配置和 CA 实例任务 ──> DNS、ACME 和存储位置
域名脚本 ──HTTPS──> /v1/certs/{name}?ca={alias} ──> 指定 CA 实例的生效和到期时间
域名脚本 ──独立读取──> 通过 HTTP(S) 下载的加密归档
IP 客户端 ──HTTPS──> /v1/ip/orders ──> 内存中的临时订单 ──> ACME
CA 验证节点 ──HTTP :80──> 目标公网 IP 的 Web 服务器 ──> 本机挑战目录
```

服务端可部署在能访问 Google Public CA 的境外网络。IP 客户端只主动访问服务端，无须访问 CA、开放管理端口或提供 SSH 凭据。CA 必须能从外部直接访问每个目标 IP 的 80 端口；出站 API 连通与入站验证连通是独立条件。客户端不接管 Web 服务器端口。

### 核心架构

单实例 Go 服务提供管理 API 和内嵌 WebUI。浏览器通过 HTTPS 同源访问，在站点的本地存储中保存已校验的管理令牌。页面启动时重新校验令牌，退出登录时清除令牌。SQLite 同时承担域名任务队列职责。IP 代申请只复用 CA 账户和 ACME 协议模块，订单仅保存在内存中。

**域名批量授权。** 一个订单包含全部域名。服务端先取得全部授权，按真实区域、凭据和记录名分组，只追加缺少的 TXT。根域名与通配符共用记录名时必须同时保留全部挑战值。整批写入后，服务端等待一次传播缓冲再开始预检。所有递归解析器在同一轮看到全部所需值后，服务端再等待一次传播缓冲，随后逐项提交 CA。批量约束作用于订单阶段，不要求供应商支持批量 API。

**调度与重试。** 首次启用、签发参数变化、手动触发和自动续期统一入队。只在短事务中领取和提交任务，网络请求不持有数据库事务。调度器按 CA 分散自动续期，按任务处理失败重试。失败保留原证书，自动重试遵守 `Retry-After`（上游要求的等待时间）。

**域名发布。** 服务端在同一事务中保存证书链、私钥和有效期，并安排发布。每次签发成功后固定写入本地明文文件。仅在有待上传的远端存储时才打包加密，同轮共用一份密文和一次尝试计数。自动重试只重试失败的上传。域名脚本独立管理存储访问、安装和重载。

**IP 代申请。** 客户端自行判断是否需要换证，生成本机私钥和 CSR。服务端校验请求并与 CA 通信，在内存中暂存订单 URL、CSR、挑战和结果。客户端写齐文件并确认后，服务端通知 CA 验证。客户端取得证书链后在本机安装并执行 Hook。服务端重启会清空临时订单，由客户端按退避策略重新申请。

## 2. 工程结构

一个 Go 模块构建两个程序。以下目录均相对于新项目根目录。

```text
cmd/acmux/              服务端参数、依赖装配、启动与退出
cmd/acmux-client/       客户端命令、配置加载与退出码
internal/protocol/      两端共享的 HTTP 请求、响应、状态和错误码
internal/server/
  config/               合并启动配置、校验字段和解析文件引用
  api/                  管理与客户端路由、身份认证、授权、输入校验
  workflow/             域名入队、续期、重试、发布与恢复
  webhook/              告警模板编译、JSON 请求体渲染和 HTTPS 投递
  ip/                   临时订单、HTTP-01 确认、证书链交付和超时释放
  store/                SQLite 建表、查询、短事务和约束
  acme/                 CA 账户、订单、授权、CSR 提交和证书链获取
  dns/                  查询委派和托管区域、追加记录、检查传播与精确删除
  artifact/             域名证书归档、加密、本地写入和远端存储上传
internal/client/
examples/               域名更新脚本和两端配置示例
docs/                   design.md、workflow.md
```

工作流负责决定下一步，协议实现只执行当前操作。HTTP 处理函数只做鉴权、查询和短事务写入，不在请求中启动签发协程。客户端不引入 DNS、远端存储写入或 ACME 账户依赖。HTTP-01 的服务端工作是保存挑战和处理确认，文件操作全部属于客户端。

| 用途 | 实施选择 |
| --- | --- |
| HTTP、日志、配置 | `net/http`、`encoding/json`、`log/slog`，服务端使用 `github.com/knadh/koanf/v2` 合并配置 |
| 持久化 | `database/sql` 搭配 SQLite 驱动，使用显式 SQL，单实例持久卷 |
| ACME | 优先评估 `golang.org/x/crypto/acme`，按所选 CA 实测外部账户绑定（EAB）、IP 标识、订单配置和订单恢复能力 |
| 证书 | `crypto/x509`、`crypto/rand`、`encoding/pem`、`net/netip`，新证书默认 ECDSA P-384，可选 P-256、RSA 2048 或 4096 位 |
| DNS | `libdns` 供应商模块，`miekg/dns` 查询，`x/net/idna` 规范化域名 |
| 归档和发布 | `archive/tar`、OpenSSL `enc` 兼容格式、可选 `filippo.io/age`、AWS SDK for Go v2 |
| 客户端运行 | Go 原生文件操作和 `os/exec`，由用户按需调用，无客户端数据库 |

在新项目中固定通过集成验收的依赖版本。选择 ACME 库时先验证目标 CA 必需的能力；缺少必需的订单配置时选择支持该能力的实现，不自行实现 ACME 签名协议。

### 证书密钥与浏览器兼容性

`key_type`（站点密钥类型）只决定域名服务端或 IP 客户端生成的叶证书密钥。新配置省略该字段时采用 `EC384`（ECDSA P-384），续期沿用已选类型。`EC256`（ECDSA P-256）仍可显式选择。ACME 账户密钥独立管理，TLS 握手的密钥交换组由实际提供 HTTPS 的服务器配置。


服务端检查本地构建的验证路径中每级 CA 的公钥，包括通常不随 `fullchain.pem` 返回的根证书。优先交付存在无 P-256 CA 验证路径的可用链。若本地所有有效路径都依赖 P-256 CA，记录 `p256_ca_in_chain`（证书链兼容性告警），提示运维人员向 CA 获取替代链或改用其他签发链，不自动重复下单。Let’s Encrypt 和 Google Public CA 的测试目录使用各自的官方测试根证书，其他目录使用运行环境的系统信任库。系统信任库可能与浏览器不同，告警不代表浏览器的最终验证结果。

## 3. 配置与持久化模型

启动配置定义服务端运行参数、令牌、本地输出路径和归档加密方式。管理 API 维护 CA 账户、DNS 凭据、远端存储和域名证书。IP 客户端自行配置本地目录、权限和 Hook。

DNS 适配器按以下 `provider`（供应商标识）选择，`credentials`（凭据对象）按供应商校验，支持同一供应商的多个账户。

| 供应商标识 | 凭据字段 |
| --- | --- |
| `route53`、`aliyun`、`tencentcloud` | `access_key`、`secret` |
| `cloudflare`、`vultr`、`digitalocean`、`linode`、`namesilo` | `api_token` |
| `ovh` | `application_key`、`application_secret`、`consumer_key`、`endpoint` |
| `namecheap`、`namedotcom` | `user`、`api_key` |

### SQLite 表

系统由单人管理。`ca_accounts` 表示服务端在各 CA 注册的 ACME 账户。SQLite 只保存这些账户以及域名业务的配置、产物和任务。IP 代申请只读取已有账户，不向 SQLite 写入 IP 配置、请求、挑战、证书链或任务。`renew_on` 保存 UTC 日期，时间戳使用 UTC Unix 秒。配置中以天为单位的字段使用整数，其余时长带单位。

每个连接开启外键和忙等待。启动时先启用 WAL，再在一个事务中初始化表和索引。初始化失败则回滚退出；重复启动保留已有数据，不写入示例资源。时间列允许在对应事件发生前为空。

```sql
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
PRAGMA journal_mode = WAL;
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS ca_accounts (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    directory TEXT NOT NULL,
    email TEXT NOT NULL,
    account_url TEXT NOT NULL,
    private_key_pem TEXT NOT NULL,
    UNIQUE (directory, account_url)
);
CREATE TABLE IF NOT EXISTS ca_account_registrations (
    ca_account_id INTEGER NOT NULL REFERENCES ca_accounts(id) ON DELETE CASCADE,
    directory_url TEXT NOT NULL,
    account_url TEXT NOT NULL,
    private_key_pem TEXT NOT NULL,
    PRIMARY KEY (ca_account_id, directory_url),
    UNIQUE (directory_url, account_url)
);
CREATE VIEW IF NOT EXISTS sslcom_registrations AS
    SELECT id AS ca_account_id, name || '_rsa' AS name, json_extract(directory,'$.url') AS directory_url,
           account_url, private_key_pem
    FROM ca_accounts
    WHERE json_extract(directory,'$.alias')='sslcom'
      AND json_extract(directory,'$.url')='https://acme.ssl.com/sslcom-dv-rsa'
    UNION ALL
    SELECT a.id, a.name || '_ecc', r.directory_url, r.account_url, r.private_key_pem
    FROM ca_accounts a JOIN ca_account_registrations r ON r.ca_account_id=a.id
    WHERE json_extract(a.directory,'$.alias')='sslcom'
      AND json_extract(a.directory,'$.url')='https://acme.ssl.com/sslcom-dv-rsa';
CREATE TABLE IF NOT EXISTS dns_accounts (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    provider TEXT NOT NULL,
    credentials TEXT NOT NULL CHECK (json_valid(credentials) AND json_type(credentials) = 'object')
);
CREATE TABLE IF NOT EXISTS storages (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE CHECK (name <> '' AND name = trim(name)),
    type TEXT NOT NULL CHECK (type IN ('s3','b2','us3','cos','kodo','r2','spaces','bos','oss','minio','obs','tos','upyun')),
    endpoint TEXT NOT NULL DEFAULT '',
    region TEXT NOT NULL DEFAULT '',
    bucket TEXT NOT NULL CHECK (bucket <> ''),
    prefix TEXT NOT NULL DEFAULT '',
    force_path_style INTEGER CHECK (force_path_style IN (0,1)),
    access_key_id TEXT NOT NULL CHECK (access_key_id <> ''),
    secret_access_key TEXT NOT NULL CHECK (secret_access_key <> '')
);
CREATE TABLE IF NOT EXISTS certs (
    id INTEGER PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    domains TEXT NOT NULL CHECK (json_valid(domains) AND json_type(domains) = 'array'
        AND json_array_length(domains) > 0),
    dns_account_id INTEGER NOT NULL REFERENCES dns_accounts(id) ON DELETE RESTRICT,
    storage_ids TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(storage_ids) AND json_type(storage_ids) = 'array'),
    key_type TEXT NOT NULL DEFAULT 'EC384' CHECK (key_type IN ('EC256','EC384','RSA2048','RSA4096')),
    enabled INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0,1))
);
CREATE INDEX IF NOT EXISTS certs_dns_account ON certs(dns_account_id);
CREATE TABLE IF NOT EXISTS issuers (
    id INTEGER PRIMARY KEY,
    cert_id INTEGER NOT NULL REFERENCES certs(id) ON DELETE CASCADE,
    ca_account_id INTEGER NOT NULL REFERENCES ca_accounts(id) ON DELETE RESTRICT,
    renew_on TEXT,
    not_before INTEGER,
    not_after INTEGER,
    fullchain_pem TEXT,
    private_key_pem TEXT,
    UNIQUE (cert_id, ca_account_id),
    CHECK ((fullchain_pem IS NULL AND private_key_pem IS NULL AND not_before IS NULL AND not_after IS NULL)
        OR (fullchain_pem IS NOT NULL AND private_key_pem IS NOT NULL AND not_before IS NOT NULL
            AND not_after IS NOT NULL AND not_before < not_after))
);
CREATE INDEX IF NOT EXISTS issuers_due ON issuers(renew_on);
CREATE TABLE IF NOT EXISTS jobs (
    id INTEGER PRIMARY KEY,
    issuer_id INTEGER NOT NULL REFERENCES issuers(id) ON DELETE CASCADE,
    kind TEXT NOT NULL CHECK (kind IN ('issue','publish')),
    status TEXT NOT NULL DEFAULT 'idle' CHECK (status IN ('idle','queued','running','retry_wait','succeeded','failed')),
    phase TEXT,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_run_at INTEGER,
    last_error TEXT CHECK (last_error IS NULL OR json_valid(last_error)),
    work TEXT CHECK (work IS NULL OR json_valid(work)),
    results TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(results) AND json_type(results) = 'object'),
    UNIQUE (issuer_id, kind)
);
CREATE INDEX IF NOT EXISTS jobs_due ON jobs(status, next_run_at);
COMMIT;
```

### 数据保留规则

**签发结果。** `issuers.fullchain_pem`（证书链，`TEXT`）按顺序保存叶证书和中间证书，`issuers.private_key_pem`（私钥，`TEXT`）保存对应的未加密 PKCS#8 PEM。首次成功前这些产物列均为 `NULL`。每个 CA 实例独立保存证书、私钥、有效期和续期日期。签发校验通过后，服务端在同一事务中替换该实例的产物。失败时保留上一套证书和私钥。数据库不保存发布归档。

**固定任务。** 新增 CA 实例时在同一事务插入 `issue`（签发）和 `publish`（发布）各一行。`jobs.issuer_id` 关联一个 CA 实例，`UNIQUE(issuer_id, kind)` 保证每个实例固定只有两条任务。目标数量不改变任务数。`job_id` 标识固定任务，历史由容器日志提供。

**发布结果。** `certs.storage_ids`（存储编号数组）引用 `storages.id`。服务端在写事务内校验绑定，删除存储前检查证书引用和待上传目标。每个实例的 `results`（最近分发结果）以存储编号的十进制字符串为键，保存当前状态、最近错误、上次成功的证书有效期与 `encryption`（加密方式）。改名保留结果，解绑清除对应结果。各目标共用实例的 `attempts`（尝试次数）和重试计划。

**临时数据。** 签发任务的 `work`（恢复数据）保存 `order`（订单 URL、截止时间、CSR 与本次明文私钥）。发布任务只保存 `pending_s3`（待上传的存储编号数组），全部上传成功后清空 `work`。`last_error` 只保存最近一次脱敏错误。本地输出不占用任务队列。

### 约束与输入

- 域名证书名全局唯一，限定为以英文字母或数字开头的 ASCII 字母、数字、点、下划线和连字符。账户、凭据各自名称唯一。删除被引用的账户或凭据返回冲突。
- `certs.domains`（域名列表）是非空 JSON 数组。同一份配置只使用一个 DNS 账户和一个可注册主域名。域名统一转成小写 ASCII、去末尾点，仅允许最左侧完整的 `*.` 通配符。通配符自动补齐其不带通配符的域名，并对完整集合去重。
- 每份配置至少选择一个 CA 账户。服务端按账户的目录别名维护 `issuers` 实例，同一配置内不允许重复别名。CA 账户选择通过 `issuers.ca_account_id` 关联保存，不在 `certs` 重复存储。
- `certs.dns_account_id` 在配置写事务内校验引用。删除被引用的 DNS 或 CA 账户返回 `409`。仅在实际读写或清理 DNS 记录时锁定所用账户，冲突修改返回 `409`。等待重试、传播和 CA 验证期间允许修改 DNS 配置。每次部署重新读取账户和凭据，同批清理沿用写入时的内存凭据。
- 服务端在每次部署挑战前根据实际写入名查询 DNS 起始授权记录（SOA），确定托管区域（zone）。区域和本批新增的 TXT 值仅保存在内存中。
- `UNIQUE(issuer_id, kind)` 对所有状态生效。删除配置时级联删除其实例和任务。
- SQLite 启用外键、WAL 和有限忙等待。领取任务时用条件更新确认仍可执行，提交后才访问外部网络。服务端启动时恢复中断任务；关闭时停止领取并保存进度。

## 4. 域名任务与续期

`kind` 表示任务类型，`status` 表示调度状态。`phase`（执行阶段）只在任务活动期间填写。

| `status` | 含义及下一步 |
| --- | --- |
| `idle` | 已配置但尚未安排执行，`next_run_at` 为空 |
| `queued` | 等待执行器领取 |
| `running` | 执行器正在推进当前阶段 |
| `retry_wait` | 等待周期检查排期，`next_run_at` 暂存失败后的首个检查时间 |
| `succeeded` | 签发已提交，或发布已结束且没有待上传项；不保证本地写入成功 |
| `failed` | 不可自动恢复或重试预算耗尽，管理员处理后可显式重开 |

域名签发阶段依次为 `ordering`（创建或恢复订单）、`preparing_dns`（整批部署与预检）、`validating`（提交挑战并等待授权）、`finalizing`（提交 CSR 并取回证书）。已有有效授权时跳过相应挑战。发布只有 `publishing`（写入指定目标）阶段。

`attempts` 记录实际启动的业务尝试次数，首次为 1；只有失败后重新执行才增加，轮询和重启恢复不计为新尝试。`jobs.work.order.deadline_at`（当前阶段的 UTC 截止时间）限制 DNS 预检或 CA 轮询的总等待时长，`next_run_at` 驱动调度。执行器在同一次运行内等待 DNS 和 CA，轮询不写入队列。截止时间只用于判断本阶段是否超时，不触发调度。`next_run_at` 在 `retry_wait` 中仅供周期检查筛选，在 `queued` 中才表示执行器可领取的时间，其他状态置空。

准备阶段的总时限为 `dns.timeout`（预检时限）加上两次 `dns.propagation_delay`（传播缓冲）。预检必须在阶段截止时间减去一次缓冲时长之前完成。重启后，服务端按订单 URL 重新读取授权，只对仍待提交的挑战重新执行两次缓冲和预检。恢复准备或验证阶段时沿用该阶段的原截止时间，时间不足则超时。

服务端按授权 URL 独立轮询，每次查询至少间隔 2 秒，并遵守更晚的 `Retry-After`。CA 在同一挑战内重试验证时，服务端只查询进度。预检超时或整批轮询返回授权失败时，服务端在清理前采集权威 DNS 应答。诊断最多耗时 10 秒，不改变失败分类和重试预算。

服务端只在本轮尝试删除自己新增的 TXT 值。删除失败时记录警告，不持久化清理清单，不安排补偿任务，也不影响签发结果或下一批部署。

### 每日检查与任务唤醒

`scheduler.per_ca_concurrency`（每个 CA 的并发签发上限）为正整数，默认 1。按规范化目录 URL 分组，同组共享额度，不同组并行。域名任务从建单到签发结束或退避占用名额，正常轮询保留名额。IP 转发仅在与 CA 通信时占用同组名额。发布不占用签发名额。

SQLite 的 `jobs` 表兼作持久化队列，每行就是一个任务。周期定时器负责检查续期计划和安排失败重试，执行器的一次性定时器负责按计划唤醒。两者在同一服务端进程中运行，直接更新同一条任务记录。

`daily_interval`（周期检查间隔）默认 `24h`，以 Unix 纪元为起点划分批次，默认每天 UTC 00:00 检查。启动补查最近一批。周期检查统一选取 `renew_on` 已到的可续期证书，并为等待重试的任务排期。`renew_on` 使用 UTC 日期字符串 YYYY-MM-DD，其余绝对时间均为 UTC Unix 整秒。每批处理当日及此前到期的计划，不按小时唤醒。首次签发、手动请求和签发后的发布可直接入队。执行器只为已排队任务中最近的 `next_run_at` 设置一个共享定时器，到点领取所有到期任务。 所有续期窗口边界按 UTC 日期比较，已错过日期的任务在本批补办。

### 域名失败重试

域名签发、续期和存储上传失败后，可重试的任务进入 `retry_wait`。下一轮周期检查为每个任务独立抽取零至 `retry_jitter`（随机延迟上限，默认 `1h`）之间的整秒数，加到本轮检查时间上。若上游 `Retry-After` 指定的时间更晚，则采用上游时间。两次尝试之间没有额外的固定等待要求。

周期检查在同一事务中把任务改为 `queued`，并将计划执行时间写入 `jobs.next_run_at`。后续检查和重启沿用已排好的时间。每个任务每个周期最多安排一次重试，自动重复提交和原证书续期日期到达都不会让它提前执行。

`max_attempts`（总尝试次数上限）包含首次执行，默认值为 7。检查间隔和次数上限必须为正，随机延迟上限可以为零且必须小于检查间隔。永久错误直接终止。DNS 传播预检、CA 状态轮询和 IP 客户端本机重试各自独立。

### 同一 CA 的自动续期排期

强制窗口只取消错峰。已达到尝试上限的任务保持 `failed`，即使证书过期也只告警，须由管理员显式重开。

`renewal`（域名续期策略）决定证书的续期窗口，`scheduler`（任务调度）控制检查周期、重试错峰和尝试次数。`renewal.before_days`（提前续期天数）默认 30 天，决定常规续期时间。`renewal.force_days`（强制续期天数）默认 7 天。剩余有效期小于或等于该阈值时，调度器停止错峰，立即安排续期。证书已过期时同时告警。

两项天数均为正整数，且 `force_days` 必须小于 `before_days`。若证书实际寿命不超过提前续期天数，调度器改用实际寿命的一半作为提前量，并将强制续期阈值限制在该提前量的一半以内，避免短期证书刚签发就再次续期。

新增并启用配置后，服务端为每个 CA 实例立即安排签发。只有某实例首次签发成功时，调度器才为该实例的第一次自动续期选择低负载日期。提交新产物前，若原 `issuers.fullchain_pem` 为 `NULL`，即为该实例首次成功。首次申请失败后重试成功也适用此规则。

首次排期按 CA 的规范化 ACME 目录 URL 分组，同一目录下不同账户和别名共享排期，测试和生产目录独立。调度器按 UTC 日期统计其他启用实例的 `issuers.renew_on`（下次自动续期日期），选择窗口内负载最小的日期，并列时选最早日期。新实例不改变已有实例的排期。

后续每次自动续期、手动续期或配置变更换证成功后，调度器按新证书的实际到期时间减去有效提前量并取 UTC 日期计算下次续期时间，不再比较 CA 负载，也不重复叠加首次错峰的偏移。证书寿命相同且按计划签发时，新的到期时间会自然错开。若后续集中手动换证使到期日重新重合，系统仍按实际到期时间排期。

排期仅由本地续期策略决定。重启和周期检查沿用已保存日期。策略变化使排期失效时采用新窗口的起始日期，不重复错峰。强制续期仍遵守自动重试上限和 CA 限流。

## 5. HTTPS 接口

接口以 `/v1` 为前缀，使用 `Authorization: Bearer <token>`。管理操作使用 `api_token`（管理令牌）。域名有效期查询和 IP 代申请共用可选的 `client_token`（客户端令牌），持有者同时拥有这两项权限，无管理权限。除客户端令牌查询成功的纯文本响应和 IP 证书交付外，正文使用 UTF-8 JSON。`GET /healthz` 只返回存活状态。

### WebUI 资源管理

界面颜色和浅色、深色模式的用法见 [WebUI 配色](webui-colors.md)。

证书、活动任务、账户和发布列表每 5 秒后台刷新当前查询。筛选条件、页码和仍存在的行选择继续保留。浏览器标签页隐藏时暂停定时刷新。

管理端通过 `GET /v1/directories` 验证令牌并读取 CA 目录。`eab_mode`（外部账户绑定要求）区分 `required`（必需）、`auto`（自动获取）和 `optional`（可选）。`GET /v1/dns-providers` 返回供应商名称和必填字段定义，`secret` 标记敏感输入。账户列表中的 `cert_count` 为关联配置数。`GET /v1/system` 只返回版本、运行时长、调度及续期参数。

`POST /v1/certs/preview` 接受完整配置 `cert` 和编辑时的配置编号 `cert_id`。响应含规范化配置、自动补齐的域名 `added_domains` 和各实例的变更 `changes`。预览不会保存、下单或写文件。提交时重新校验当前状态。

`GET /v1/overview` 按配置去重统计全部配置和三类异常。列表查询 `GET /v1/certs` 的 `attention` 筛选支持 `expiring`（有效且进入续期窗口）、`issue_failed`（签发失败）及 `publish_error`（远端存储分发失败）。`ca` 按目录别名筛选，`expires_from` 和 `expires_to` 指定到期时间范围，使用 Unix 秒，包含起点、不含终点。多个实例条件须由同一实例满足，响应保留全部实例并提供 `matched_issuer_ids`（匹配编号）。

`GET /v1/jobs` 按编号分页查询当前任务，支持 `kind`（任务类型）、`issuer_id`（实例编号）和可重复的 `status`（任务状态）。`GET /v1/publish` 支持按存储编号 `storage_id` 和目标状态 `status` 筛选。重新排队和上传失败时保留同一目标上次成功发布的信息，首次成功前为空。

WebUI 与命令行调用相同的资源接口。下表中的方法直接作用于所在列的路径。集合查询返回 `200`，新增返回 `201`，账户返回资源 ID，证书配置返回完整详情及各实例排期，详情与更新返回 `200`，删除成功返回 `204`。

| 资源 | 列表与新增：`GET`、`POST` | 详情、修改与删除：`GET`、`PUT`、`DELETE` |
| --- | --- | --- |
| 域名证书配置 | `/v1/certs` | `GET /v1/certs/{name}`；`PUT`、`DELETE` 使用 `/v1/certs/{cert_id}` |
| CA 账户 | `/v1/ca-accounts` | `/v1/ca-accounts/{id}` |
| DNS 账户 | `/v1/dns-accounts` | `/v1/dns-accounts/{id}` |

域名证书配置接受 `name, domains, dns_account_id, ca_account_ids, key_type, enabled, storage_ids`，示例见第 8 节。`domains` 是同一可注册域名下的非空名称列表。服务端自动补齐通配符对应的裸域名；每份配置使用一个 DNS 账户和至少一个 CA 账户。`PUT` 完整替换配置，`enabled` 控制整份配置的自动调度。执行中修改签发参数返回 `409`。启用的新配置自动为每个 CA 建立独立签发任务；域名集合、CA 账户或密钥类型变化时按差异安排对应实例换证。单独修改 DNS 账户或凭据只影响后续 DNS 操作。允许 `storage_ids: []`，此时仍写入本地明文文件；开启自动调度时只补发至新增存储。写入响应按 `issuers` 返回每个实例的 `task_ids`。

账户创建接受 `name, directory, email` 和 `eab`（外部账户绑定材料，包含 `kid` 和 `hmac_key`）。创建 Actalis、Google Trust Services 和 SSL.com 账户时必须提供 EAB，其余目录按各自的注册规则处理。内置 `zerossl` 未提供 EAB 时，服务端用注册邮箱向 `https://api.zerossl.com/acme/eab-credentials-email` 申请绑定材料。服务端生成账户私钥，注册成功后将账户 URL 和未加密的 PKCS#8 PEM 私钥存入 SQLite。EAB 仅用于注册。账户允许修改名称和邮箱。

内置 SSL.com 账户分别注册 RSA 和 ECC 目录，并在 SQLite 中保存两套注册身份。数据库视图 `sslcom_registrations` 根据账户名称生成 `_rsa` 和 `_ecc` 后缀。域名和 IP 签发根据证书密钥类型选择目录和对应身份。续签与恢复使用订单的证书签名请求确定密钥类型。

DNS 凭据接受 `name, provider, credentials`。凭据对象明文存入 SQLite，更新时省略则沿用，提供则整体替换。管理端的 DNS 账户详情查询仅返回供应商定义的非秘密字段，例如密钥 ID 和用户名。账户私钥、EAB 和 DNS 密钥均不回显、不写日志。`GET /v1/directories` 和 `GET /v1/storages` 返回非秘密选项。

删除被引用的账户或凭据、删除正在签发或发布的配置时返回 `409`。删除配置同步移除其实例、任务和数据库中的密钥材料，并清除各实例对应的本地证书文件；旧名称查询返回 `404`。删除不向 CA 发起吊销，也不删除外部副本。

CA 账户顺序变化不重建实例。按目录别名更换 CA 账户时保留实例编号并仅为该实例重新签发。新增 CA 会创建一个新实例，移除 CA 会删除对应实例和本地文件，同时保留远端对象。单独改名不重新签发。提交后旧名立即失效，开启自动调度时已有证书按新名重写本地并上传至所有关联存储，归档内目录也使用新名。旧对象由存储管理员处理。正在发布时改名或修改目标返回 `409`。

关闭自动调度时，将尚未领取的排队和等待重试任务恢复为 `idle`（空闲）。已经执行的签发继续完成 DNS 清理，成功后仍发布本轮证书。执行中的发布完成当前轮次。关闭期间允许手动签发和重发，失败后不自动重试。证书改名或新增存储不会单独触发自动发布。普通保存与重启保留已受理的手动任务及本轮发布。

重新开启自动调度时，保留已排队或运行中的任务。其余实例按证书和续期计划分别处理。无证书、续期日期缺失或已到、存在可恢复工作或已耗尽尝试次数的实例重新排队，仍受上游限流约束。其余有效实例沿用已有排期。

Google 的 `google` 和 `google_test` 要求管理员在创建账户时提供对应环境的 `eab.kid`（绑定密钥编号）和 `eab.hmac_key`（无填充 Base64url 编码的绑定密钥）。缺少必需参数或只提供一项时返回 `400 invalid_eab`。管理员自行取得 Google 绑定材料，服务端完成 ACME 注册。普通 CA 直接注册，ZeroSSL 可自动获取绑定材料。账户私钥由服务端生成，不提供导入接口。

### WebUI 操作与进度

| 操作 | 方法与路径 | 行为 |
| --- | --- | --- |
| 签发或换证 | `POST /v1/issuers/issue` | 为选中的一个或多个 CA 实例安排签发，复用在途任务并遵守上游限流 |
| 重新发布 | `POST /v1/issuers/{id}/publish` | `{}` 重写本地并上传全部关联存储；`{"storage_id":0}` 只补写本地；`{"storage_id":1}` 只补发指定存储。三种请求互斥 |
| 查询任务 | `GET /v1/jobs/{id}` | 返回类型、状态、阶段、尝试次数、调度时间和脱敏错误；等待排期时显示检查时间，排期后显示执行时间 |
| 发布概览 | `GET /v1/publish` | 默认合并本地和远端存储。`storage_id=0` 列出已有证书的实例，包括关闭自动调度的实例。本地行的 `status` 为空字符串，按状态筛选只返回远端存储的结果 |

手动签发请求示例为 `{"items":[{"issuer_id":11,"name":"example.org","ca":"letsencrypt_test"},{"issuer_id":12,"name":"example.org","ca":"google_test"}]}`。单条签发只传一项。`items`（目标列表）不能为空，每项须提供正整数 `issuer_id`（实例编号）、非空 `name`（配置名）和 `ca`（签发机构目录别名）。服务端按首次出现顺序去重。同一编号对应不同名称或别名时，整批返回 `400`。服务端在同一事务中核对目标并按当前配置入队，数据库写入失败时整批回滚。

服务端返回 `202` 和 `items`（逐项回执）。每项包含 `issuer_id` 和 `status`（受理状态）。`queued`（已排队）和 `running`（复用执行中的任务）均返回 `job_id`（任务编号）。实例已删除或名称、别名不匹配时，该项返回 `not_found`（原目标已失效），不影响其他项。即使所有目标均已失效，服务端仍返回逐项回执。

手动签发跳过本地排期和随机延迟，仍须遵守 CA 的 `Retry-After`（最早允许重试时间），已有适用订单时复用。签发失败时保留原产物，成功后重新计算该实例的续期日期。WebUI 按任务编号查询进度，任务结束后刷新证书详情。

单实例远端分发入队后返回 `202` 和 `job_id`，已有活动分发时返回原任务编号。前置条件不满足时返回 `409`。单独补写本地或全量重发但没有远端存储时，写入成功返回 `204`，失败返回 `500`。全量重发已入队时，`local_status` 单独报告本地写入结果。

管理员调用 `POST /v1/issuers/publish` 批量重新分发已有证书。批量分发不创建 CA 订单。请求范围如下：

| 操作范围 | 请求示例 | 写入范围 |
| --- | --- | --- |
| 指定分发记录 | `{"items":[{"issuer_id":11,"storage_id":0},{"issuer_id":11,"storage_id":1},{"issuer_id":12,"storage_id":2}]}` | 仅补写实例 11 的本地文件、上传实例 11 到存储 1、上传实例 12 到存储 2 |
| 指定实例的全部存储 | `{"items":[{"issuer_id":11},{"issuer_id":12}]}` | 每个实例的本地文件和全部关联远端 |
| 全系统指定存储 | `{"all":true,"storage_id":2}` | 检查所有实例，向关联存储 2 的实例补发；指定 `0` 时只处理已有证书的本地文件 |
| 全系统全部存储 | `{"all":true}` | 对全部实例执行整实例重发 |

`items`（非空目标列表）与 `all`（全系统范围，只能为 `true`）互斥。列表中的 `issuer_id`（实例编号）必须为正整数，`storage_id`（存储编号）必须全部指定或全部省略。`0` 表示本地，正整数表示远端。只有 `all` 可搭配顶层存储编号。显式 `null`、无效范围或未知字段返回 `400`。服务端按首次出现顺序去重，同一实例选择不同目标时保留每条记录。

服务端返回 `202` 和 `items`（逐项回执）。每项包含 `issuer_id` 和 `status`（受理状态）。指定存储时，每个目标都返回 `storage_id`，包括本地的 `0`。同一实例的有效远端共用一个 `job_id`（任务编号），`queued` 表示已排队，最终结果见分发记录。`busy`（实例忙碌）、`not_found`（实例不存在）、`no_certificate`（尚无证书）及 `storage_not_configured`（未关联此存储）均表示跳过。未选远端的分发结果保持不变。

远端入队事务提交后再写本地文件。本地回执为 `local_written`（写入成功）或 `local_failed`（写入失败），不产生远端任务编号。整实例重发按实例返回一项，有远端入队时由 `local_status` 单独报告本地结果。本地写入失败不会撤销已排队的远端任务。

### 管理接口数据格式

账户新增返回 `{"id":1}`，证书配置新增与更新均返回完整详情。配置写入响应的每个 `issuer` 项包含本次排入执行的 `task_ids`，没有新排期时返回空数组。账户详情返回 `id, name, directory, email, account_url`，更新接受 `name, email`；DNS 账户详情返回 `id, name, provider`。选项接口返回 `items` 数组，目录项为 `name, url`，存储列表提供公开配置及 `cert_count`（引用证书数），并在顶层返回 `archive_ready`（加密材料是否就绪）与 `encryption`。

资源列表及发布概览接受 `page`（从 1 开始）和 `page_size`（默认 20，允许 1 至 100），返回 `items, page, page_size, total`。配置列表接受 `name`（子串）、`enabled`（布尔值）、`status`（签发状态），按匹配实例最早到期时间升序，空值最后，同值按配置编号升序。配置详情返回共享配置字段和 `issuers` 数组，每个实例包含 `issuer_id, ca_account_id, ca, not_before, not_after, renew_on, issue, publish, publish_results`。任务详情包含 `id, cert_id, issuer_id, kind, status, phase, attempts, next_run_at, last_error`。发布概览按配置编号、实例编号排序，每个实例先列本地，再按名称列出远端存储，每项包含 `cert_id, issuer_id, name, ca, storage_id, storage_name, status, not_before, not_after, encryption, last_error`。尚无结果的时间、错误和格式返回 `null`。

`GET /v1/certs` 支持按名称、启用状态和任一实例的签发状态筛选，按匹配实例到期时间排序。`GET /v1/certs/{name}` 按唯一配置名查询，纯数字也按名称处理。管理令牌可读取共享配置和全部实例详情。客户端令牌必须提供唯一的 `ca` 查询参数，服务端只返回匹配实例的有效期。修改和删除使用配置编号，签发和发布使用实例编号。

过期与否按当前时间和 `not_after` 计算，续期失败不会让仍有效的证书显示为已过期。服务器只能报告已签发或已发布，不能据此推断主机已安装。

管理接口按声明字段构造响应，不返回证书原文、私钥、凭据、令牌或 `jobs.work`。域名 API 不提供文件、下载链接或预签名 URL。

### 域名脚本只读接口

域名脚本使用 `client_token` 调用 `GET /v1/certs/{name}?ca={alias}`。服务端按配置名和 CA 目录别名查询，只返回该实例的 `not_before`（生效时间）和 `not_after`（到期时间），均为 UTC Unix 秒。成功时返回 `200 text/plain`，单行格式为 `not_before not_after`，两个十进制整数以一个 ASCII 空格分隔，末尾为 LF。例如 `1700000000 1705000000`。缺少、留空或重复传入 `ca` 时返回 `400`；实例不存在或尚无证书时返回 `404`。管理令牌仍返回 JSON 详情，错误响应沿用 JSON。

目标主机定时执行 `examples/update.sh [--force]`。在权限为 `700` 的部署副本中填写 `ACMUX_URL`（服务地址）、`ACMUX_CLIENT_TOKEN`（客户端令牌）、`CERT_DIR`（安装根目录）和 `CERT_OWNER`（用户:组）。`ACMUX_URL` 支持 HTTP 和 HTTPS。HTTP 会明文传输客户端令牌，仅适用于可信网络。`CERT_LIST` 每项填写配置名和 CA 别名，用空格分隔。每个配置名只选一个 CA，安装路径为 `<CERT_DIR>/<name>/`。

`ARCHIVE_URL`（归档下载根地址）包含存储前缀。脚本通过 HTTP 或 HTTPS 下载 `<ca>/<name>.tar.enc`，使用与服务端一致的 `ARCHIVE_PASSWORD`（归档密码）解密。建议使用 HTTPS，HTTP 仅用于可信网络。脚本依赖 Bash、GNU coreutils、flock、curl、tar 和 OpenSSL。`TG_TOKEN`（机器人令牌）和 `CHAT_ID`（聊天编号）同时填写时启用 Telegram 通知。

### IP 专用客户端接口

IP 代申请只使用 `/v1/ip/orders`。令牌只授予调用权限，CA 通过 HTTP-01 验证地址控制权。客户端将 `ips`（地址列表）写入 CSR，生成随机 `request_id`（本次申请编号），在本机保存后提交。服务端按调用令牌与申请编号定位内存订单，重发相同请求复用订单，不要求预先登记客户端或证书。

| 方法与路径 | 请求和响应 |
| --- | --- |
| `POST /v1/ip/orders` | 提交 `request_id, ca_account, csr_pem`，从已验签的 CSR 提取公网 IP 集合，返回 `202` 和订单状态 |
| `GET /v1/ip/orders/{request_id}` | 返回 `request_id, status, expires_at, error_code`；等待部署时附 `challenges`（挑战列表） |
| `POST /v1/ip/orders/{request_id}/ready` | 提交 `challenge_ids`（本轮完整挑战 ID 集合），确认后进入验证，重复确认不再次通知 CA |
| `GET /v1/ip/orders/{request_id}/certificate` | 成功时返回 PEM 证书链，允许在确认接收前重复下载 |
| `DELETE /v1/ip/orders/{request_id}` | 客户端已安全保存结果或放弃申请时释放内存，返回 `204` |

临时状态依次为 `ordering`（下单）、`awaiting_challenge`（等待文件）、`validating`（验证中）、`finalizing`（完成订单）和 `succeeded`（可下载）；失败为 `failed`。`expires_at` 是本次内存订单的失效时间。服务端超时或重启后，查询返回 `404`，客户端先检查本机已有材料再决定是否重申。

### 通用错误

通用状态与 `code` 对应为 `400 invalid_request`、`401 unauthorized`、`403 forbidden`、`404 not_found`、`409 conflict` 和 `429 rate_limited`。具体错误码优先，例如 `{"code":"invalid_eab","message":"绑定参数不完整"}`。

无效输入返回 `400`，未认证返回 `401`，无权访问返回 `403`，资源不存在返回 `404`，状态冲突、同编号不同申请或错误挑战集合返回 `409`。错误体包含 `code`（稳定错误码）和 `message`（脱敏说明）。限流时返回 `429` 并传递可用的 `Retry-After`。

## 6. 证书包与加密

SQLite 是域名证书和私钥的权威来源。`local_storage`（本地输出根目录）默认使用程序同目录下的 `data/certs`，不可关闭。每个 CA 实例成功签发后按 `<local_storage>/<ca>/<name>/` 写入明文 `fullchain.pem` 和 `private.key`。`<ca>` 取 CA 账户的目录别名，`<name>` 为证书配置名，均须为安全的单段名称。目录权限 `0700`，文件 `0600`。在同一文件系统暂存并成对切换，失败保留旧版。

启动时，服务端逐个核对已启用且有证书的实例。如果任一文件缺失或内容与 SQLite 不符，服务端就成对重写；内容一致则跳过。自动写入失败只记录错误，不影响签发、上传或其他实例。管理员可以在分发管理的本地筛选结果中单独或批量补写，操作不访问 CA 或远端存储。

**所有远端存储共用 `archive`（发布加密配置）。** `encryption` 默认为 `openssl`，可选 `age`。两种格式均使用 `archive.password`。已配置远端存储时，缺少密码会导致启动失败。IP 客户端只接收 PEM 链，不处理域名归档。

每轮域名换证生成新的站点私钥，同一轮重试和恢复复用该轮密钥。仅重新发布或修改名称时，直接使用当前证书及其配对私钥。

| 项目 | 文件约定 |
| --- | --- |
| 明文归档 | 未压缩 tar，只包含 `<name>/fullchain.pem` 和 `<name>/private.key` 两个普通文件 |
| 证书链 | PEM 格式，叶证书在前，随后是中间证书 |
| 私钥 | 未加密的 PKCS#8 PEM，外层归档负责加密 |
| OpenSSL 对象名 | `<prefix>/<ca>/<name>.tar.enc`，前缀可为空 |
| OpenSSL 二进制内容 | ASCII `Salted__`、8 字节随机盐、AES-256-CBC 密文，采用 PKCS#7 填充，不做 Base64 编码 |
| 密钥派生 | PBKDF2-HMAC-SHA256，10 000 次迭代，输出依次取 32 字节密钥和 16 字节初始化向量 |
| age 对象名 | `<prefix>/<ca>/<name>.tar.age`，采用标准 age 二进制格式和 scrypt 密码模式 |

最低解密基线为 Debian 12 自带的 OpenSSL 3.0。写入端必须固定使用 8 字节盐，不能随构建机的 OpenSSL 默认值变化。Debian 12 解密命令不传 `-saltlen`；支持该参数的新版本在加密和解密时均显式指定 `-saltlen 8`。以下是 Debian 12 的解密契约，`ARCHIVE_PASSWORD` 是解密脚本中设置的 Bash 变量，`decoded.tar` 位于私有暂存目录。

```sh
openssl enc -d -aes-256-cbc -salt -pbkdf2 -iter 10000 -md sha256 \
  -pass fd:3 3<<<"$ARCHIVE_PASSWORD" -in example-web.tar.enc -out decoded.tar
```

兼容性验收以服务端输出的样本为输入。`cmp example-web.tar decoded.tar` 必须成功，归档成员及证书、私钥配对必须正确。选择 age 时，运行 `age -d -o plain.tar archive.tar.age` 并按提示输入密码，得到相同的明文结构。

`archive.password` 直接填写单行高熵口令，按原值使用。每次加密生成新盐。服务端在内存中将私钥与证书链一起打包，再按全局配置加密。更换密码或格式后，更新下载端配置并重新分发。相同路径的对象会被覆盖，其他后缀的对象会保留。旧公钥归档仍需原身份文件解密，切换前请按需备份。

OpenSSL CBC 文件本身不提供消息认证。依靠受控存储写权限和经过证书校验的 HTTPS 传输保护来源；安装前检查归档结构、受信任的证书链、有效期以及公私钥匹配。需要文件自身提供认证加密时统一选用 age。不得将解密输出直接输送给写入正式目录的解包命令。

## 7. 客户端文件与 Hook

客户端只在本地配置的 `http_webroot`（挑战根目录）和每张证书的 `cert_dir`（证书安装目录）内写入。服务端不传路径、属主、脚本或命令。挑战令牌只接受非空 Base64url 字符，不含路径分隔符。按证书加本地排他锁，避免定时与手动同步重叠。

```text
<http_webroot>/.well-known/acme-challenge/<token>   仅公开本轮挑战响应
<cert_dir>/.pending/<request_id>/             私钥、CSR、挑战清单及待安装证书链
<cert_dir>/fullchain.pem                      当前证书链
<cert_dir>/private.key                        当前私钥
```

安装目录不得位于公开 Web 目录下。私钥和在途材料默认仅属主可读写，按本机配置授予服务进程必要的组读权限。安装前钩子使用暂存路径，安装后钩子使用正式路径。临时备份仅用于本次安装回滚。

| Hook | 执行条件 |
| --- | --- |
| `pre_challenge` | 首次写入本轮 HTTP-01 文件前，失败时不确认就绪 |
| `post_challenge` | 本轮挑战结束并清理后，恢复临时环境 |
| `pre_install` | 新证书校验通过、替换前，失败时继续使用旧证书 |
| `post_install` | 替换后按顺序检查配置并重载，失败时执行回滚 |
| `on_failure` | 向本机报告失败，不递归触发自身 |

每个 Hook 是本机配置的参数数组列表。直接执行程序，设置超时，以非零退出码或超时判定失败。环境变量 `ACME_CERT_NAME`、`ACME_CERT_DIR` 指明证书名和安装根目录；安装阶段另提供 `ACME_FULLCHAIN_FILE`、`ACME_KEY_FILE`、`ACME_NOT_AFTER`，分别指向候选或当前文件及到期时间。失败时 `ACME_ERROR` 提供脱敏原因。Hook 权限由本机运行账户决定，外部程序的副作用由运维人员控制。

## 8. 配置契约

### 服务端

服务端按 `--config`、`ACMUX_CONFIG`、程序同目录下的 `data/config.yaml` 的优先顺序选择一个文件。数据库默认使用程序同目录下的 `data/acmux.db`。指定路径为空、文件不存在或不可读时启动失败。`config` 模块使用独立的 Koanf 实例，依次加载内置默认值、YAML 文件和显式设置的环境变量，后者覆盖前者。使用 `providers/file`、`parsers/yaml` 和 `providers/env/v2`，按下表精确映射变量名，保留字段内的下划线。

| 环境变量 | 覆盖字段 |
| --- | --- |
| `ACMUX_LISTEN` | `listen` |
| `ACMUX_DATABASE` | `database` |
| `ACMUX_API_TOKEN` | `api_token` |
| `ACMUX_CLIENT_TOKEN` | `client_token` |
| `ACMUX_IP_ORDER_TIMEOUT` | `ip_order_timeout` |
| `ACMUX_ARCHIVE_ENCRYPTION` | `archive.encryption` |
| `ACMUX_ARCHIVE_PASSWORD` | `archive.password` |
| `ACMUX_SCHEDULER_DAILY_INTERVAL` | `scheduler.daily_interval` |
| `ACMUX_SCHEDULER_RETRY_JITTER` | `scheduler.retry_jitter` |
| `ACMUX_SCHEDULER_MAX_ATTEMPTS` | `scheduler.max_attempts` |
| `ACMUX_SCHEDULER_PER_CA_CONCURRENCY` | `scheduler.per_ca_concurrency` |
| `ACMUX_RENEWAL_BEFORE_DAYS` | `renewal.before_days` |
| `ACMUX_RENEWAL_FORCE_DAYS` | `renewal.force_days` |
| `ACMUX_DNS_TIMEOUT` | `dns.timeout` |

未设置的变量保留原值。加载器按配置字段类型解析整数和带单位的时长，再严格解码为配置结构体。显式空值、未知的 `ACMUX_` 变量、未知 YAML 字段、类型错误或无效续期窗口均使启动失败，日志只指出字段及原因。路径选择变量单独处理。数组、目录映射、Webhook 配置和存储位置只从 YAML 读取。配置变更在重启时生效，既有 CA 账户、DNS 凭据和域名证书由 SQLite 管理，启动时不覆盖。

以下 YAML 列出内置 CA 目录和运行参数。`directories` 可补充自定义 HTTPS 目录，已注册账户引用的别名不可改指其他 CA。`domain_profiles` 可按目录别名指定域名订单的 `profile`（签发策略名），省略时采用 CA 默认。IP 订单由服务端按目录别名读取可选的 `ip_profiles` 映射，未指定时使用 CA 默认策略。目录登记只表示可选择该地址，投产前按 CA 分别验收注册、域名和 IP 下单能力。

ACMUX 内置 Let’s Encrypt 和 Google Public CA 的官方测试根证书，分别用于校验对应测试目录签发的证书链。其他目录使用系统根证书。[Let’s Encrypt 测试根证书](https://letsencrypt.org/docs/staging-environment/#root-cas) · [Google 测试根证书](https://pki.goog/test_roots.pem)

`api_token` 必填。`client_token` 可省略，设置时必须非空且与管理令牌不同。省略时不注册 IP 路由，只有管理员能查询证书详情。Compose 示例默认仅启用管理接口；需要客户端功能时，在 `environment` 中加入 `ACMUX_CLIENT_TOKEN: "${ACMUX_CLIENT_TOKEN:?required}"`。

```yaml
listen: 127.0.0.1:8080
# database defaults to data/acmux.db next to acmux
ip_order_timeout: 15m
directories:
  actalis: https://acme-api.actalis.com/acme/directory
  letsencrypt: https://acme-v02.api.letsencrypt.org/directory
  letsencrypt_test: https://acme-staging-v02.api.letsencrypt.org/directory
  zerossl: https://acme.zerossl.com/v2/DV90
  sslcom: https://acme.ssl.com/sslcom-dv-rsa
  google: https://dv.acme-v02.api.pki.goog/directory
  google_test: https://dv.acme-v02.test-api.pki.goog/directory
renewal:
  before_days: 30
  force_days: 7
scheduler:
  per_ca_concurrency: 1
  daily_interval: 24h
  retry_jitter: 1h
  max_attempts: 7
dns:
  propagation_delay: 20s
  poll_interval: 10s
  timeout: 10m
  resolvers: ["1.1.1.1:53", "8.8.8.8:53"]
archive:
  encryption: openssl
  password: "<归档加密口令>"
# local_storage: /var/lib/acmux/certs
```

通过 Web 控制台的存储页或 `POST /v1/storages` 新增存储。必填字段为 `name`、`type`（服务商）、`bucket`、`access_key_id`（访问密钥 ID）和 `secret_access_key`（秘密密钥），`region`（地域）和 `endpoint`（服务地址）由服务商决定，`prefix`（对象前缀）可选。手动填写的服务地址必须使用 HTTPS。配置保存在 SQLite 中，请保护数据库及其备份。仅本地输出时可省略 `archive`；缺少归档密码时不能新增远端存储。

`GET /v1/storages` 的 `providers`（服务商选项）提供地域模式、示例、地址要求和寻址策略。支持 `s3`（AWS 或通用兼容服务）、`b2`、`us3`、`cos`、`kodo`、`r2`、`spaces`、`bos`、`oss`、`minio`、`obs`、`tos`、`upyun`。R2 和 MinIO 要求完整 HTTPS 地址。R2 签名地域固定为 `auto`，又拍云使用 `none`，MinIO 默认 `us-east-1`。其余服务需要填写实际地域，US3 使用 `s3-cn-bj` 这样的标识。地址留空时由服务商规则或 AWS SDK 生成。

`force_path_style`（强制路径寻址）省略或为 `null` 时使用服务商默认值，`true` 表示路径寻址，`false` 表示使用虚拟主机优先的 SDK 策略。OSS、OBS 和 TOS 固定使用虚拟主机；COS 和 BOS 默认使用虚拟主机。响应中的 `effective`（生效参数）包括地域、地址和寻址方式，AWS 自动地址留空。编辑时提交顶层输入字段，勿把推导值写入覆盖项。

`GET /v1/storages` 列出全部目标，`GET /v1/storages/{id}` 返回目标详情。内置本地目标的 `id` 为 `0`，`type` 为 `local`，`path` 为输出目录，`required`（强制绑定）和 `read_only`（只读）均为 `true`。远端目标使用正整数编号，`type` 为对应服务商标识，两项标志均为 `false`。证书的 `storage_ids` 只提交可选的远端存储编号。`PUT /v1/storages/{id}` 更新配置，省略秘密密钥时沿用原值，更换服务商、访问密钥 ID 或实际服务地址时必须重新提交秘密密钥（包括由地域变化导致的地址变化）。响应不会返回秘密密钥。目标改名或轮换凭据不会重新排队，下一次上传读取当前凭据。已绑定的目标只能改名和轮换凭据，改址需创建新目标并替换绑定。解绑后可调用 `DELETE /v1/storages/{id}` 删除配置，远端文件保留。

`POST /v1/storages/test` 测试新配置。`POST /v1/storages/{id}/test` 接受完整连接草稿，传 `{}` 测试已保存的配置。测试会在目标前缀下写入并保留 `.acmux/write-test`，不保存草稿、不使用证书或私钥。

### 容器部署

SQLite 数据库、WAL 文件和备份均按明文私钥保护。仅允许服务端运行账户和授权运维人员访问，本机使用方只读挂载所需证书目录，不能挂载整个数据卷。

使用多阶段构建：构建阶段按项目固定的 Go 工具链编译 `cmd/acmux`，运行阶段使用 `FROM antonhub/debian-baseimage:latest`，复制二进制到 `/app/acmux`。保留基础镜像的 tini 和 runit 入口。在用户初始化之后执行 `/etc/cont-init.d/90-acmux`，为 `app` 创建权限为 `0700` 的数据目录 `/app/data`；数据库权限为 `0600`。只读配置文件须允许映射后的 `app` 读取。

`/etc/service/acmux/run` 为可执行脚本，设置 `umask 077` 后执行 `exec chpst -u app /app/acmux`。宿主机通过 `PUID`、`PGID` 指定运行用户和组的编号。反向代理提供外部 HTTPS。

```yaml
services:
  acmux:
    image: antonhub/acmux:latest
    restart: unless-stopped
    environment:
      ACMUX_LISTEN: "0.0.0.0:8080"
      ACMUX_API_TOKEN: "${ACMUX_API_TOKEN:?required}"
      PUID: "1000"
      PGID: "1000"
    healthcheck:
      test: ["CMD", "curl", "-fsS", "http://127.0.0.1:8080/healthz"]
      interval: 30s
      timeout: 5s
      retries: 3
    ports:
      - "127.0.0.1:8080:8080"
    volumes:
      - ./data:/app/data
```

启动前将示例配置复制到宿主机的 `./data/config.yaml`。容器默认使用 `/app/data/config.yaml`、`/app/data/acmux.db` 和 `/app/data/certs`。容器内的监听地址由环境变量覆盖，宿主机仅在回环接口发布端口。每个数据卷只运行一个服务端实例。更新环境变量后重建容器并复用原数据卷；进程收到 `SIGTERM`（终止信号）后停止领取任务并保存进度。

### 证书配置资源

以下为 `POST /v1/certs` 的域名证书请求。`EC256`、`EC384` 分别指定 ECDSA P-256、P-384；`RSA2048`、`RSA4096` 指定对应位数的 RSA 密钥。`ca_account_ids` 选择多个 CA，`dns_account_id` 选择共享 DNS 账户。服务端从输入顺序中的首个规范化域名推导默认名称。

```json
{
  "name":"example-web", "dns_account_id":2, "ca_account_ids":[1,2], "enabled":true,
  "domains":["example.org","*.example.org"],
  "key_type":"EC384",
  "storage_ids":[1]
}
```

### IP 客户端

客户端默认读取 `~/.acmux-client.yaml`，也可用 `--config` 指定路径。客户端 `server.token` 直接填写服务端 `client_token` 的值，部署时替换示例占位符，配置文件仅运行账户可读。`ip_order_timeout` 限制服务端临时订单的存活时间。`ca_account` 是服务端已注册的 CA 账户名称（例如 `google-prod`），不是目录别名。用户可修改账户名，改名后须同步更新客户端，旧名不保留别名。`ips` 是非空的公网 IPv4 或 IPv6 地址列表，单个地址也用列表。客户端将地址写入 CSR，申请正文无需重复发送地址。示例地址仅用于说明格式。

`sync [name]` 优先恢复本机待安装结果，缺少证书、IP 集合变化、密钥算法或规格变化，或剩余有效期不超过 `renew_before_days`（每张 IP 证书的提前续期天数，正整数，默认 1 天）时申请新证书。`issue <name>` 主动申请，`status` 显示本机证书和仍在进行的申请。客户端对临时失败额外重试 3 次，分别等待 10 秒、15 秒和 25 秒，并遵守更晚的 `Retry-After`。客户端每次运行后退出，由用户决定下次调用时间。按完整时长比较，不对剩余天数取整。阈值应短于证书寿命，否则每次调用都会申请。退出码 `0` 表示成功或正常等待，`1` 表示操作失败，`2` 表示启动配置无效。 比较公钥时检查算法、曲线或 RSA 位数。仅更改账户、钩子或路径不主动换证，新账户在下次申请时使用。迁移安装目录时须一并迁移证书和私钥，否则按缺失处理。

```yaml
server:
  endpoint: https://acme.example.org
  token: "<部署时填写客户端令牌>"
poll_interval: 5s
run_timeout: 20m
hook_timeout: 30s
certificates:
  - name: shanghai-ip
    renew_before_days: 1
    ca_account: google-prod
    key_type: EC384
    ips: ["203.0.113.10"]
    http_webroot: /var/lib/acme
    cert_dir: /etc/nginx/certs/shanghai-ip
    hooks:
      post_install:
        - ["/usr/sbin/nginx", "-t"]
        - ["/usr/bin/systemctl", "reload", "nginx"]
```

目标 Web 服务器须在公网 IP 的 80 端口将 `/.well-known/acme-challenge/<token>` 映射到本机 `http_webroot` 下的同名路径，直接返回挑战正文。
## 9. 运行边界与参考规范

服务端使用结构化容器日志，记录证书名、任务编号、阶段、耗时和脱敏错误。服务端和客户端均不记录私钥、凭据、令牌、挑战响应或未脱敏的上游响应。

Webhook 默认关闭。在 YAML 中配置 `webhook.url`（接收地址）后，服务端在签发或分发最终失败、证书进入强制续期窗口仍未换证或过期时，通过 HTTPS POST 发送 JSON。通知失败仅记录日志，不改变任务结果。

周期扫描提交事务后，后台协程按批次顺序逐条发送告警。调度器在投递期间继续领取任务。待发告警只保存在内存中，服务退出时取消投递。

省略 `webhook.body`（请求体）时，服务端发送下表中的全部 JSON 字段。指定对象时，服务端只发送该对象，并按 Go `text/template` 语法渲染字符串值，再序列化为 JSON。嵌套对象和数组遵循相同规则，字段名、数字、布尔值和 `null` 保持原样。模板结果始终是字符串。启动时解析并试渲染模板，失败则拒绝启动。

| 默认 JSON 字段 | 模板变量 | 含义 |
| --- | --- | --- |
| `event` | `{{.Event}}` | 事件类型：`issue_failed`、`publish_failed`、`renewal_due` 或 `expired` |
| `name` | `{{.Name}}` | 证书配置名 |
| `ca` | `{{.CA}}` | 签发机构目录别名 |
| `issuer_id` | `{{.IssuerID}}` | 证书实例编号 |
| `job_id` | `{{.JobID}}` | 任务编号 |
| `error_code` | `{{.ErrorCode}}` | 错误代码，无错误时为空字符串 |
| `not_after` | `{{.After}}` | 到期时间（Unix 秒），无证书时为 `null` |

参见 [Telegram 配置示例](../examples/config.yaml)。在私有配置中替换机器人令牌和聊天编号。可用 `{{if .After}}{{.After}}{{end}}` 在有到期时间时显示该值。

规范依据：[RFC 8555（ACME）](https://www.rfc-editor.org/rfc/rfc8555.html)、[RFC 8738（IP 标识验证）](https://www.rfc-editor.org/rfc/rfc8738.html)。CA 策略和账户开放能力以目标环境的订单验收为准。
