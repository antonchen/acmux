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
