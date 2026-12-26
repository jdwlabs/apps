# platform-e2e-api

Live API gate for the jdwlabs platform: Playwright `api-gate` suite exercising every frozen-contract operation against a deployed environment.

## Run

    docker run --rm \
      -e E2E_PROFILE=non-public \
      -e E2E_USER_EMAIL -e E2E_USER_PASSWORD \
      -e E2E_ADMIN_EMAIL -e E2E_ADMIN_PASSWORD \
      jdwlabs/platform-e2e-api:<version>

`E2E_PROFILE` is one of `non-public`, `prd-public`, `non-incluster`, `prd-incluster`. prd profiles run only `@prd-safe` tests and never create users. Reports are written to `/e2e/report`.

## On demand: parity and load

Both refuse prd. The entrypoint selects `api-gate`, and a second `--project` adds to it rather than replacing it, so override the entrypoint:

    docker run ... --entrypoint npx jdwlabs/platform-e2e-api:<version> \
      playwright test --config playwright.config.ts --project parity

`parity` issues every contract operation to the JVM and the Go services and fails on any difference outside the declared ones, and on any step that should succeed and does not. It needs the admin account and `E2E_PARITY_JVM_URL`, `E2E_PARITY_GO_IDENTITY_URL`, `E2E_PARITY_GO_PROFILE_URL`, and writes `parity.md`. The JVM and Go URLs must differ. Before writing anything it signs in to both, refuses prd token issuers, requires both Go URLs to answer 404 for `/openapi/api-docs`, which only the JVM serves, requires the JVM to accept a token issued by Go, and requires both to hold the same admin record and both profile services to list the same profiles, which shows they share a database (a database cloned from another would also pass). At least one profile must exist. `load` paces read-only gate requests; it needs `E2E_LOAD_RPS` (max 50) and `E2E_LOAD_DURATION_SECONDS` (max 3600). It aborts and fails once more than `E2E_LOAD_ABORT_ERROR_RATE` (default 0.5, 1 disables) of the last five seconds of answers, at least 20, are errors.
