# platform-e2e-ui

Live browser suite for the jdwlabs platform: Playwright `ui-live` flows through the container shell, authui, usersui and rolesui against real backends.

## Run

    docker run --rm --ipc=host \
      -e E2E_PROFILE=non-public \
      -e E2E_USER_EMAIL -e E2E_USER_PASSWORD \
      -e E2E_ADMIN_EMAIL -e E2E_ADMIN_PASSWORD \
      jdwlabs/platform-e2e-ui:<version>

`E2E_PROFILE` is `non-public` or `prd-public`; prd runs only `@prd-safe` tests and never creates users. Reports and failure screenshots are written to `/e2e/report`.

Do not pass `--trace on`: a trace can record sign-in details.

## Secrets in reports

- Passwords are typed in a way that keeps them out of Playwright's step log, so a failed or timed out step does not print them to the console, `junit.xml` or `results.json`.
- Traces are off and the page snapshot in `error-context.md` is disabled, because both record passwords. Do not turn them back on with `--trace` for a run whose output is shared.
- Bearer tokens are redacted from API connection errors. Nothing else is redacted: reports name the test accounts' email addresses and screenshots show whatever was on screen. Treat `/e2e/report` as internal.
