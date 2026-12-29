#!/bin/sh
# Gets an issuer's public keys for PostgREST, which doesn't do so itself:
#
#   PGRST_DB_URI=... keys.sh https://login.example.com/oauth/v2/keys /etc/postgrest-keys/jwks.json
#
# Run it every few minutes, and once before PostgREST starts. When something is
# wrong with the answer the old file stays, and this doesn't exit 0. It needs
# psql, and curl or wget. The file must be in a folder that PostgREST sees, not
# mounted alone: it is replaced, not written over.
set -eu
[ $# = 2 ] || { sed -n '2,9p' "$0" >&2; exit 2; }
address=$1 file=$2
fail() { echo "keys.sh: $*; the old keys stay" >&2; exit 1; }

# Whoever can change the keys on their way can sign in as anybody. So only https,
# and no redirect, which could lead away from it.
only='=https'
case $address in
https://*) ;;
*) [ "${ALLOW_HTTP:-}" = 1 ] || fail "the address must start with https://"; only='=http,https' ;;
esac

new=$(mktemp "$file.XXXXXX")
trap 'rm -f "$new"' EXIT
if command -v curl >/dev/null; then
	got=$(curl -fsS --max-time 10 --proto "$only" "$address") || fail "no answer from $address"
else
	got=$(wget -S -T 10 -O - "$address" 2>"$new") || fail "no answer from $address: $(tail -n 1 "$new")"
	grep -qi '^ *HTTP/' "$new" || fail "this wget doesn't show what was answered; install curl"
	! grep -qi '^ *location:' "$new" || fail "$address leads to another address; use that one"
fi

# When PostgREST can't read one key, it takes the text of the whole file as a
# shared secret, without a word, and an issuer's text is public. So the file is
# made anew from the keys known to work, by Postgres, which reads the JSON. And
# it holds a random part, so that nobody could guess it whatever happens.
psql -X -A -t -q -v ON_ERROR_STOP=1 -v got="$got" "$PGRST_DB_URI" >"$new" <<'SQL' || fail "Postgres could not read the answer of $address"
WITH answer AS MATERIALIZED (SELECT :'got'::text AS t),
set AS MATERIALIZED (SELECT CASE WHEN t IS JSON OBJECT THEN t::jsonb -> 'keys' END AS keys FROM answer),
one AS (SELECT k FROM set, jsonb_array_elements(CASE jsonb_typeof(keys) WHEN 'array' THEN keys ELSE '[]' END) k
  WHERE jsonb_typeof(k) = 'object' AND jsonb_typeof(k -> 'kid') = 'string' AND k ->> 'kid' <> ''
    AND coalesce(k ->> 'use', 'sig') = 'sig'),
good AS (
  SELECT jsonb_build_object('kty', 'RSA', 'kid', k -> 'kid', 'use', 'sig', 'n', k -> 'n', 'e', k -> 'e') AS k FROM one
  WHERE k ->> 'kty' = 'RSA' AND k ->> 'n' ~ '^[A-Za-z0-9_-]+$' AND length(k ->> 'n') BETWEEN 342 AND 1400 AND length(k ->> 'n') % 4 <> 1
    AND k ->> 'e' ~ '^[A-Za-z0-9_-]{2,6}$' AND length(k ->> 'e') <> 5
  UNION ALL
  SELECT jsonb_build_object('kty', 'EC', 'kid', k -> 'kid', 'use', 'sig', 'crv', k -> 'crv', 'x', k -> 'x', 'y', k -> 'y') FROM one
  WHERE k ->> 'kty' = 'EC' AND k ->> 'x' ~ '^[A-Za-z0-9_-]+$' AND k ->> 'y' ~ '^[A-Za-z0-9_-]+$' AND length(k ->> 'x') = length(k ->> 'y')
    AND length(k ->> 'x') = CASE k ->> 'crv' WHEN 'P-256' THEN 43 WHEN 'P-384' THEN 64 WHEN 'P-521' THEN 88 END
  UNION ALL
  SELECT jsonb_build_object('kty', 'OKP', 'kid', k -> 'kid', 'use', 'sig', 'crv', 'Ed25519', 'x', k -> 'x') FROM one
  WHERE k ->> 'kty' = 'OKP' AND k ->> 'crv' = 'Ed25519' AND k ->> 'x' ~ '^[A-Za-z0-9_-]{43}$')
SELECT jsonb_build_object('keys', jsonb_agg(k), 'random', gen_random_uuid()::text || gen_random_uuid()) FROM good HAVING count(*) > 0;
SQL
[ -s "$new" ] || fail "$address did not answer with public keys"

chmod 644 "$new"
mv "$new" "$file"

# Also when nothing changed: PostgREST may have missed the last time.
psql -X -q -v ON_ERROR_STOP=1 "$PGRST_DB_URI" -c "NOTIFY pgrst, 'reload config'"
