#!/usr/bin/env bash
# Optional: lets a developer sign in as the system account. Without the variable
# the seeded value stays, which no password matches.
if [ -n "${AUTHDB_SYSTEM_PASSWORD:-}" ]; then
  # The password travels as a bind parameter and parameter logging is off, so it
  # reaches neither a process list nor the server log, even when a statement
  # fails. Cost 10 matches what both sign-in services encode at.
  psql --set ON_ERROR_STOP=1 --quiet --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
\getenv system_password AUTHDB_SYSTEM_PASSWORD
BEGIN;
SET LOCAL log_parameter_max_length = 0;
SET LOCAL log_parameter_max_length_on_error = 0;
CREATE EXTENSION pgcrypto;
UPDATE auth.users
SET password = crypt($1, gen_salt('bf', 10))
WHERE email_address = 'system@jdwlabs.com'
\bind :system_password \g
DROP EXTENSION pgcrypto;
COMMIT;
SQL
fi
