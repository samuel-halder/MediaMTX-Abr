#!/usr/bin/env bash
# Install the complete stack on a fresh Debian/Ubuntu server.
set -euo pipefail

die() { printf '%s\n' "$*" >&2; exit 1; }

[[ $EUID == 0 ]] || die "Run with sudo bash deploy.sh."
[[ -t 0 ]] || die "Run interactively to enter the DNS names and certificate email."

script=$(realpath -- "${BASH_SOURCE[0]}")
root=$(dirname -- "$script")
target=/opt/mediamtx-ui
source_build=false
if grep -qx '# MTXUI_EMBEDDED_SOURCE_BEGIN' "$script"; then
  package_dir=$(mktemp -d)
  trap 'rm -rf -- "$package_dir"' EXIT
  awk '/^# MTXUI_EMBEDDED_SOURCE_BEGIN$/ { payload=1; next } /^MTXUI_EMBEDDED_SOURCE_END$/ { exit } payload' "$script" |
    base64 -d | tar -xzf - -C "$package_dir"
  root=$package_dir
fi
if [[ -f $root/Dockerfile && -f $root/abr/Dockerfile && -f $root/compose.yaml ]]; then
  source_build=true
fi

valid_domain() {
  local label
  local -a labels
  [[ ${#1} -le 253 && $1 == *.* && $1 != *. && $1 != .* && $1 != *..* ]] || return 1
  IFS=. read -r -a labels <<<"$1"
  for label in "${labels[@]}"; do
    [[ $label =~ ^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$ ]] || return 1
  done
  [[ ${labels[-1]} =~ ^[a-zA-Z] ]]
}

read -r -p 'UI subdomain (e.g. mtx.example.org): ' domain
read -r -p 'Viewer subdomain (blank to use the UI host): ' view
read -r -p 'Certbot email: ' email
domain=${domain,,}
view=${view,,}
valid_domain "$domain" || die "Enter a valid UI hostname."
[[ -z $view ]] || valid_domain "$view" || die "Enter a valid viewer hostname."
[[ $email =~ ^[^[:space:]@]+@[^[:space:]@]+\.[^[:space:]@]+$ ]] || die "Enter a valid email."
[[ $view != "$domain" ]] || view=""
hosts=("$domain")
[[ -z $view ]] || hosts+=("$view")
for host in "${hosts[@]}"; do
  getent ahostsv4 "$host" >/dev/null || die "Create the A record for $host before deploying."
done

apt-get update
apt-get install -y ca-certificates curl nginx certbot
if ! docker compose version >/dev/null 2>&1; then
  # shellcheck source=/dev/null
  . /etc/os-release
  case $ID in debian|ubuntu) ;; *) die "Install Docker Compose v2 for your distribution and rerun." ;; esac
  install -d -m 0755 /etc/apt/keyrings
  curl -fsSL "https://download.docker.com/linux/$ID/gpg" -o /etc/apt/keyrings/mediamtx-docker.asc
  chmod a+r /etc/apt/keyrings/mediamtx-docker.asc
  printf 'deb [arch=%s signed-by=/etc/apt/keyrings/mediamtx-docker.asc] https://download.docker.com/linux/%s %s stable\n' \
    "$(dpkg --print-architecture)" "$ID" "$VERSION_CODENAME" >/etc/apt/sources.list.d/mediamtx-docker.list
  apt-get update
  apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
fi
systemctl enable --now docker
install -d -m 0755 "$target" /var/www/mediamtx-acme
version=""
if $source_build; then
  [[ "$root" == "$target" ]] || install -m 0644 "$root/compose.yaml" "$target/compose.yaml"
  install -m 0644 "$root/deploy/compose.behind-proxy.yaml" "$target/compose.behind-proxy.yaml"
  version=local
  docker build -t ghcr.io/samuel-halder/mediamtxui:local "$root"
  docker build -t ghcr.io/samuel-halder/mediamtxui-abr:local -f "$root/abr/Dockerfile" "$root"
else
  base=${MTXUI_RELEASE_BASE:-https://github.com/samuel-halder/MediaMTX-Abr/releases/latest/download}
  for file in compose.yaml compose.behind-proxy.yaml; do
    curl -fsSL "$base/$file" -o "$target/$file.download"
    mv "$target/$file.download" "$target/$file"
  done
  grep -q 'mediamtxui-abr:' "$target/compose.yaml" || die "This release does not include ABR. Run deploy.sh from the source tree or set MTXUI_RELEASE_BASE to an ABR release."
fi

# Keep other operator settings on reruns.
envfile="$target/.env"
tmp=$(mktemp "$target/.env.XXXXXX")
if [[ -f $envfile ]]; then
  awk '!/^(DOMAIN|VIEW_DOMAIN|COMPOSE_FILE|MTXUI_VERSION|UI_BIND|UI_PORT)=/' "$envfile" >"$tmp"
fi
{
  printf '\nDOMAIN=%s\nVIEW_DOMAIN=%s\nCOMPOSE_FILE=compose.yaml:compose.behind-proxy.yaml\nUI_BIND=127.0.0.1\nUI_PORT=8080\n' "$domain" "$view"
  if [[ -n $version ]]; then printf 'MTXUI_VERSION=%s\n' "$version"; fi
} >>"$tmp"
mv "$tmp" "$envfile"

site=/etc/nginx/sites-available/mediamtx-ui
http_site=/etc/nginx/sites-available/mediamtx-ui-http
enabled=/etc/nginx/sites-enabled/mediamtx-ui
cert="/etc/letsencrypt/live/$domain"
cat >/etc/nginx/conf.d/mediamtx-ui-playback.conf <<'EOF'
map $uri $mediamtx_ui_log_request {
    default 1;
    ~^/abr/ 0;
    ~^/api/v1/(public|live)/hls/ 0;
}
EOF
write_http() {
  local host
  for host in "${hosts[@]}"; do
    cat <<EOF
server {
    listen 80;
    server_name $host;
    access_log /var/log/nginx/access.log combined if=\$mediamtx_ui_log_request;
    location ^~ /.well-known/acme-challenge/ { root /var/www/mediamtx-acme; }
    location / { return 301 https://$host\$request_uri; }
}
EOF
  done
}
write_http >"$http_site"
ln -sfn "$http_site" /etc/nginx/sites-enabled/mediamtx-ui-http
nginx -t
systemctl enable --now nginx
systemctl reload nginx
certargs=()
for host in "${hosts[@]}"; do certargs+=(-d "$host"); done
certbot certonly --webroot --webroot-path /var/www/mediamtx-acme --non-interactive --agree-tos \
  --email "$email" --cert-name "$domain" --expand --keep-until-expiring "${certargs[@]}"

cat >"$site" <<EOF
server {
    listen 443 ssl;
    access_log /var/log/nginx/access.log combined if=\$mediamtx_ui_log_request;
    server_name ${hosts[*]};
    ssl_certificate $cert/fullchain.pem;
    ssl_certificate_key $cert/privkey.pem;
    add_header Strict-Transport-Security "max-age=31536000" always;
    client_max_body_size 0;
    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host \$host;
        proxy_set_header X-Forwarded-For \$remote_addr;
        proxy_set_header X-Forwarded-Host \$host;
        proxy_set_header Forwarded "";
        proxy_set_header X-Forwarded-Proto \$scheme;
        proxy_set_header Connection "";
        proxy_buffering off;
        proxy_request_buffering off;
        proxy_read_timeout 1h;
    }
}
EOF
ln -sfn "$site" "$enabled"
nginx -t
systemctl enable --now nginx
systemctl reload nginx
install -d /etc/letsencrypt/renewal-hooks/deploy
printf '#!/bin/sh\nset -eu\nnginx -t\nsystemctl reload nginx\n' >/etc/letsencrypt/renewal-hooks/deploy/mediamtx-ui-nginx
chmod 0755 /etc/letsencrypt/renewal-hooks/deploy/mediamtx-ui-nginx
systemctl enable --now certbot.timer

cd "$target"
docker compose up -d --wait --wait-timeout 180
printf 'UI https://%s\nViewing https://%s\n' "$domain" "${view:-$domain}"
if token=$(docker compose exec -T sidecar /mtxui setup-token 2>/dev/null); then
  printf 'Setup token %s\n' "$token"
fi
