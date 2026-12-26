# platform-e2e-ui

Live browser suite for the jdwlabs platform: Playwright `ui-live` flows through the container shell, authui, usersui and rolesui against real backends.

## Run

    docker run --rm --ipc=host \
      -e E2E_PROFILE=non-public \
      -e E2E_USER_EMAIL -e E2E_USER_PASSWORD \
      -e E2E_ADMIN_EMAIL -e E2E_ADMIN_PASSWORD \
      jdwlabs/platform-e2e-ui:<version>

`E2E_PROFILE` is `non-public` or `prd-public`; prd runs only `@prd-safe` tests and never creates users. Reports, screenshots and traces are written to `/e2e/report`. Traces record passwords and tokens: do not publish them.
