#!/bin/sh
# Gets an issuer's public keys for PostgREST, which doesn't do so itself:
#
#   PGRST_DB_URI=... keys.sh https://login.example.com/oauth/v2/keys /etc/postgrest-keys/jwks.json
#
# Run it every few minutes, and once before PostgREST starts. When something is
# wrong with the answer the old file stays, and this exits 1. It needs psql, and
# curl or wget. The file must be in a folder that PostgREST sees, not mounted alone:
# it is replaced, not written over.
set -eu
[ $# = 2 ] || { sed -n '2,10p' "$0" >&2; exit 2; }
address=$1 file=$2

# Whoever can change the keys on their way can sign in as anybody.
case $address in
https://*) ;;
*) [ "${ALLOW_HTTP:-}" = 1 ] || { echo "keys.sh: the address must start with https://" >&2; exit 1; } ;;
esac

if command -v curl >/dev/null; then
	keys=$(curl -fsS --max-time 10 "$address")
else
	keys=$(wget -q -T 10 -O - "$address")
fi

# Postgres reads the JSON. Each key must be public and have a name. The keys go in
# as text, never as SQL.
ok=$(psql -X -A -t -q -v ON_ERROR_STOP=1 -v keys="$keys" "$PGRST_DB_URI" <<'SQL'
SELECT CASE WHEN :'keys' IS JSON OBJECT THEN jsonb_path_exists(:'keys'::jsonb, '$.keys[*]')
  AND NOT EXISTS (SELECT FROM jsonb_path_query(:'keys'::jsonb, '$.keys[*]') k
    WHERE (k ->> 'kty' IN ('RSA', 'EC', 'OKP') AND k ->> 'kid' <> '') IS NOT TRUE) ELSE false END
SQL
)
[ "$ok" = t ] || { echo "keys.sh: $address did not answer with public keys; the old ones stay" >&2; exit 1; }

new=$(mktemp "$file.XXXXXX")
trap 'rm -f "$new"' EXIT
printf '%s' "$keys" >"$new"
chmod 644 "$new"
mv "$new" "$file"

# Also when nothing changed: PostgREST may have missed the last time.
psql -X -q -v ON_ERROR_STOP=1 "$PGRST_DB_URI" -c "NOTIFY pgrst, 'reload config'"
