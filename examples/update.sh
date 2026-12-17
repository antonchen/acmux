#!/usr/bin/env bash
# Run a private copy (chmod 700) periodically, or pass --force to reinstall.
set +ax
set -euo pipefail
umask 077
export LC_ALL=C

unset ACMUX_CLIENT_TOKEN ARCHIVE_PASSWORD TG_TOKEN CHAT_ID
ACMUX_URL=''  # Prefer HTTPS: HTTP sends the client token in cleartext.
ACMUX_CLIENT_TOKEN=''
ARCHIVE_URL=''  # HTTP(S) base URL including the storage prefix
ARCHIVE_PASSWORD=''
CERT_DIR='/etc/nginx/certs'
CERT_OWNER='root:root'
CERT_LIST=(
    # 'configuration-name ca-alias'
    # 'example.org letsencrypt'
)
TG_TOKEN=''
CHAT_ID=''

reload() {
    nginx -t && systemctl reload nginx.service
}

notify() {
    printf '%s\n' "$1" >&2
    [[ -n $TG_TOKEN && -n $CHAT_ID ]] || return 0
    printf '[%s] %s' "$(hostname)" "$1" | curl -fsS --max-time 15 \
        --config <(printf 'url = "https://api.telegram.org/bot%s/sendMessage"\n' "$TG_TOKEN") \
        --data-urlencode "chat_id=$CHAT_ID" --data-urlencode 'text@-' >/dev/null || true
}

retry() {
    local attempt
    for attempt in 1 2 3; do
        if "$@"; then return 0; fi
        if (( attempt < 3 )); then sleep 3; fi
    done
    return 1
}

query_dates() {
    local status
    status=$(printf 'Authorization: Bearer %s\n' "$ACMUX_CLIENT_TOKEN" |
        curl -sS --max-time 20 -H @- -o "$tmp/result" -w '%{http_code}' \
            "${ACMUX_URL%/}/v1/certs/$name?ca=$ca") || return 1
    [[ $status == 200 ]] || return 1
    read -r not_before not_after <"$tmp/result" || return 1
    [[ $not_before =~ ^[0-9]+$ && $not_after =~ ^[0-9]+$ && $not_before -lt $not_after ]]
}

dates() {
    local start end
    openssl x509 -in "$1" -noout -dates >"$tmp/dates" || return 1
    { read -r start && read -r end; } <"$tmp/dates" || return 1
    before=$(date -u -d "${start#notBefore=}" +%s) || return 1
    after=$(date -u -d "${end#notAfter=}" +%s)
}

fetch_pair() {
    local help
    local -a salt=()
    curl -fsS --max-time 60 -o "$tmp/object" "${ARCHIVE_URL%/}/$ca/$name.tar.enc" || return 1
    help=$(openssl enc -help 2>&1) || return 1
    if [[ $help == *-saltlen* ]]; then salt=(-saltlen 8); fi
    openssl enc -d -aes-256-cbc -salt "${salt[@]}" -pbkdf2 -iter 10000 -md sha256 \
        -pass fd:3 3<<<"$ARCHIVE_PASSWORD" -in "$tmp/object" -out "$tmp/plain.tar" || return 1
    tar -tf "$tmp/plain.tar" | sort >"$tmp/members" || return 1
    printf '%s\n' "$name/fullchain.pem" "$name/private.key" | cmp - "$tmp/members" || return 1
    tar -tvf "$tmp/plain.tar" | awk 'substr($0,1,1)!="-" {exit 1}' || return 1
    tar -xOf "$tmp/plain.tar" -- "$name/fullchain.pem" >"$tmp/fullchain.pem" || return 1
    tar -xOf "$tmp/plain.tar" -- "$name/private.key" >"$tmp/private.key"
}

check_pair() {
    local chain="$1/fullchain.pem"
    openssl verify -purpose sslserver -untrusted "$chain" "$chain" >/dev/null || return 1
    openssl x509 -in "$chain" -noout -pubkey >"$tmp/public" || return 1
    openssl pkey -in "$1/private.key" -passin pass: -pubout | cmp -s - "$tmp/public"
}

download() {
    fetch_pair && dates "$tmp/fullchain.pem" &&
        [[ $before == "$not_before" && $after == "$not_after" ]] && check_pair "$tmp"
}

install_pair() {
    local dest="$CERT_DIR/$name" file
    local -a owner=(-o "${CERT_OWNER%:*}" -g "${CERT_OWNER#*:}")
    if [[ ! -d $dest ]]; then install -d -m 0750 "${owner[@]}" "$dest" || return 1; fi
    for file in fullchain.pem private.key; do
        install -m 0440 "${owner[@]}" "$tmp/$file" "$tmp/new-$file" || return 1
    done
    # Keep the previous chain until both replacements have succeeded.
    if [[ -f $dest/fullchain.pem ]]; then ln -f "$dest/fullchain.pem" "$tmp/previous" || return 1; fi
    mv -fT "$tmp/new-fullchain.pem" "$dest/fullchain.pem" || return 1
    if ! mv -fT "$tmp/new-private.key" "$dest/private.key"; then
        if [[ -f $tmp/previous ]]; then mv -fT "$tmp/previous" "$dest/fullchain.pem"
        else rm -f -- "$dest/fullchain.pem"; fi
        return 1
    fi
    touch "$CERT_DIR/.reload"
}

if (( $# > 1 )) || [[ $# == 1 && $1 != --force ]]; then echo "Usage: $0 [--force]" >&2; exit 2; fi
for key in ACMUX_URL ARCHIVE_URL; do
    if [[ ! ${!key} =~ ^https?://[^/[:space:]] ]]; then
        echo "Set $key to an HTTP or HTTPS base URL." >&2
        exit 2
    fi
done
[[ -n $ACMUX_CLIENT_TOKEN && ${#CERT_LIST[@]} -gt 0 ]] || {
    echo 'Configure ACMUX_CLIENT_TOKEN and CERT_LIST first.' >&2; exit 2;
}
: "${ARCHIVE_PASSWORD:?Set the OpenSSL archive password}"
if [[ ! -d $CERT_DIR ]]; then install -d -m 0750 -g "${CERT_OWNER#*:}" "$CERT_DIR"; fi
exec 9>"$CERT_DIR/.update.lock"
flock -n 9
tmp=$(mktemp -d "$CERT_DIR/.update.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
failed=0
for entry in "${CERT_LIST[@]}"; do
    read -r name ca extra <<<"$entry"
    if [[ ! $name =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ || ! $ca =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ || -n $extra ]]; then
        notify "Invalid CERT_LIST entry: $entry"; failed=1; continue
    fi
    if ! retry query_dates; then
        notify "$name ($ca): cannot query certificate dates"; failed=1; continue
    fi
    current="$CERT_DIR/$name/fullchain.pem"
    if [[ ${1:-} != --force && -f $current ]] && dates "$current" &&
        (( not_after <= after && not_before <= before )) && check_pair "$CERT_DIR/$name"; then
        if ! openssl x509 -in "$current" -noout -checkend 1728000 >/dev/null; then
            notify "$name ($ca): no newer certificate, expires within 20 days"
        fi
        continue
    fi
    rm -f -- "$tmp/previous"
    if retry download && install_pair; then
        printf '%s (%s): installed\n' "$name" "$ca"
    else
        notify "$name ($ca): certificate update failed"; failed=1
    fi
done
if [[ -f $CERT_DIR/.reload ]]; then
    if reload; then rm -- "$CERT_DIR/.reload"
    else notify 'Nginx reload failed'; failed=1; fi
fi
exit "$failed"
