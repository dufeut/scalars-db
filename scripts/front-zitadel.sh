#!/usr/bin/env bash
# docs/postgrest.md with a real Zitadel: starts it all, makes two people, runs
# `front`, changes Zitadel's signing key while requests go on, runs `front`
# again, and removes everything. It takes about two minutes, and needs Docker,
# Go, curl and jq. KEEP=1 leaves it running.
set -euo pipefail
cd "$(dirname "$0")/.."
export MSYS_NO_PATHCONV=1 # Git Bash: leave the containers' paths alone
compose() { docker compose -f docker-compose.front.yml "$@"; }
work=$(mktemp -d)
! command -v cygpath >/dev/null || work=$(cygpath -m "$work") # as Windows programs read it
asking=
finish() {
	[ -z "$asking" ] || kill "$asking" 2>/dev/null || true
	rm -rf "$work"
	[ "${KEEP:-}" = 1 ] || compose down -v --timeout 1 >/dev/null 2>&1
}
trap finish EXIT
say() { printf '\n== %s\n' "$*"; }

say "Postgres and Zitadel"
compose up -d --wait db zitadel
db=postgres://%s:test@$(compose port db 5432)/app
zitadel=http://$(compose port zitadel 8080)
admin=$(compose exec -T db cat /shared/admin.pat | tr -d '\r\n')

# ask <method> <path> <token> [curl's arguments]
ask() {
	local method=$1 path=$2 token=$3
	shift 3
	curl -fsS --max-time 20 -X "$method" "$zitadel$path" -H 'Host: zitadel.test:8080' -H "Authorization: Bearer $token" "$@"
}
api() { ask "$1" "$2" "$admin" -H 'Content-Type: application/json' -d "${3:-{\}}"; }

say "Two projects and two people"
app=$(api POST /management/v1/projects '{"name":"app"}' | jq -r .id)
elsewhere=$(api POST /management/v1/projects '{"name":"elsewhere"}' | jq -r .id)
person() { # prints id and secret
	local id
	id=$(api POST /management/v1/users/machine "{\"userName\":\"$1\",\"name\":\"$1\",\"accessTokenType\":\"ACCESS_TOKEN_TYPE_JWT\"}" | jq -r .userId)
	echo "$1 $(api PUT "/management/v1/users/$id/secret" | jq -r .clientSecret)"
}
ann=$(person ann) bob=$(person bob)
# token <"name secret"> <project>
token() {
	curl -fsS --max-time 20 "$zitadel/oauth/v2/token" -H 'Host: zitadel.test:8080' -u "${1% *}:${1#* }" -d grant_type=client_credentials \
		--data-urlencode "scope=openid urn:zitadel:iam:org:project:id:$2:aud" | jq -r .access_token
}
# lifetime <seconds>, of new tokens
lifetime() { api PUT /admin/v1/settings/oidc "{\"accessTokenLifetime\":\"$1s\",\"idTokenLifetime\":\"3600s\",\"refreshTokenIdleExpiration\":\"3600s\",\"refreshTokenExpiration\":\"7200s\"}" >/dev/null; }
lifetime 1
expired=$(token "$ann" "$app")
SECONDS=0
lifetime 3600
A=$(token "$ann" "$app") B=$(token "$bob" "$app") other=$(token "$ann" "$elsewhere")
jq -rR 'split(".")[1] | gsub("-";"+") | gsub("_";"/") | @base64d | fromjson | {iss, aud, lives: (.exp - .iat)}' <<<"$A"

say "The database and the API, as in docs/postgrest.md"
go build -o "$work/scalars-db" ./cmd/scalars-db
sdb() { "$work/scalars-db" "$@"; }
psql() { compose exec -T db psql -X -q -v ON_ERROR_STOP=1 -U postgres app "$@"; }
psql -c "CREATE ROLE app_owner LOGIN PASSWORD 'test'"
sdb api-roles --user-role app_user --owner app_owner --issuer http://zitadel.test:8080 | psql
psql -c "CREATE ROLE app_user_login LOGIN NOINHERIT PASSWORD 'test'" \
	-c 'GRANT app_user, app_user_anon, "http://zitadel.test:8080" TO app_user_login' \
	-c 'REVOKE CONNECT ON DATABASE app FROM PUBLIC' -c 'GRANT CONNECT ON DATABASE app TO app_owner, app_user_login'
# shellcheck disable=SC2059
export SCALARS_DB_URL=$(printf "$db" app_owner)
sdb apply scripts/front-zitadel.migrations.json --user-role app_user --issuer http://zitadel.test:8080 --audience "$app"
export AUDIENCE=$app
compose up -d --wait keys postgrest caddy
url=http://$(compose port caddy 80)

# org <token>: makes one with a customer, and prints its workspace
org() {
	local ws
	ws=$(curl -fsS --retry 10 --retry-all-errors --retry-delay 1 "$url/rpc/create_org" -H "Authorization: Bearer $1" -H 'Content-Profile: scalars_access' -H 'Content-Type: application/json' -d '{"name":"Acme"}' | jq -r '.[0].workspace_id')
	curl -fsS "$url/crm_customer" -H "Authorization: Bearer $1" -H "X-Workspace-Id: $ws" -H 'Content-Type: application/json' -d '{"name":"x","email":"x@example.com"}'
	echo "$ws"
}
mine=$(org "$A") others=$(org "$B")
front() { # front <token> [unknown_key]
	jq -n --arg e "$expired" --arg o "$other" --arg u "${2:-}" '{format: "scalars-front/1", tokens: ({expired: $e, other_audience: $o} + if $u == "" then {} else {unknown_key: $u} end)}' >"$work/tokens.json"
	SCALARS_FRONT_TOKEN=$1 sdb front "$url/crm_customer" --workspace "$mine" --other-workspace "$others" --tokens "$work/tokens.json"
}

say "front"
[ $SECONDS -gt 65 ] || sleep $((65 - SECONDS)) # a minute more is allowed for clocks
front "$A"

say "Another signing key, while requests go on"
webkeys() { api POST "/zitadel.webkey.v2.WebKeyService/$1" "${2:-}"; }
old=$(webkeys ListWebKeys | jq -r '.webKeys[] | select(.state == "STATE_ACTIVE") | .id')
printf '%s' "$A" >"$work/now"
(
	n=0
	while [ ! -e "$work/stop" ]; do
		code=$(curl -s -w '%{http_code}' "$url/crm_customer" -H "Authorization: Bearer $(cat "$work/now")" -H "X-Workspace-Id: $mine" | tail -c 3) || true # 000 when nothing answered
		n=$((n + 1))
		[ "$code" = 200 ] || echo "request $n, $(date +%T): $code" >>"$work/failed"
	done
	echo "$n" >"$work/n"
) &
asking=$!
keys() { compose exec -T keys sh /etc/postgrest/keys.sh http://zitadel.test:8080/oauth/v2/keys /keys/jwks.json; }
new=$(webkeys CreateWebKey '{"ecdsa":{"curve":"ECDSA_CURVE_P256"}}' | jq -r .id)
keys # the new key is published before it is used
sleep 1
webkeys ActivateWebKey "{\"id\":\"$new\"}" >/dev/null
A2=$(token "$ann" "$app")
jq -rR 'split(".")[0] | @base64d | fromjson | {alg}' <<<"$A2"
printf '%s' "$A2" >"$work/now.new" && mv "$work/now.new" "$work/now"
sleep 1
webkeys DeleteWebKey "{\"id\":\"$old\"}" >/dev/null
keys
sleep 1
touch "$work/stop"
wait "$asking"
asking=
echo "$(cat "$work/n") requests, $(cat "$work/failed" 2>/dev/null | wc -l) failed"
[ ! -e "$work/failed" ] || { cat "$work/failed"; exit 1; }

say "front again; the first key's token is now one of an unknown key"
front "$A2" "$A"
say "all good"
