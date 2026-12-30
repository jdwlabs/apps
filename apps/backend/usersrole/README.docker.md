# jdwlabs/usersrole

Users & roles **backend service** for the jdwlabs platform.

![Docker Image Version](https://img.shields.io/docker/v/jdwlabs/usersrole?sort=semver)
![Docker Image Size](https://img.shields.io/docker/image-size/jdwlabs/usersrole/latest)
![Docker Pulls](https://img.shields.io/docker/pulls/jdwlabs/usersrole)

## What it is

A Spring Boot (Java 21) REST service backing the platform's user and role management.
It exposes secured endpoints consumed by the `usersui` and `rolesui` micro-frontends
and persists to the `jdwlabs/authdb` PostgreSQL database. Built with Jib on an
`eclipse-temurin:21` base.

## Quick start

```bash
docker run -p 8080:8080 \
  -e SPRING_DATASOURCE_URL=jdbc:postgresql://authdb:5432/jdw \
  -e SPRING_DATASOURCE_USERNAME=jdw \
  -e SPRING_DATASOURCE_PASSWORD=change-me \
  jdwlabs/usersrole:latest
```

## Exposed ports

| Port   | Purpose                          |
| ------ | -------------------------------- |
| `8080` | HTTP API (incl. actuator health) |

## Environment variables

Standard Spring Boot externalized config. Common overrides:

| Name                         | Purpose                        |
| ---------------------------- | ------------------------------ |
| `SPRING_DATASOURCE_URL`      | JDBC URL for the auth database |
| `SPRING_DATASOURCE_USERNAME` | database user                  |
| `SPRING_DATASOURCE_PASSWORD` | database password              |

`UR_CORS_ALLOWED_ORIGIN_PATTERNS` takes comma-separated allowed origins and
defaults to `https://*.jdwlabs.com` only.

Public sign-up (`POST /auth/user`) answers 403 unless
`UR_PUBLIC_SIGN_UP_ENABLED=true`. Admins create accounts through
`POST /api/users`.

Wrong passwords are limited per account and password checks per replica.
`UR_SIGN_IN_LIMIT_MODE` is `off`, `report` (the default: answer as before and
count what would have been refused in `sign_in_refusals_total`) or `enforce`
(answer 429). In YAML, quote `"off"`: unquoted it becomes `false`, which means `report`.

## Tags

| Tag         | Meaning                        |
| ----------- | ------------------------------ |
| `latest`    | most recent release            |
| `{version}` | specific semver (e.g. `1.2.3`) |

## Source & license

Source: <https://github.com/jdwlabs/apps>
License: PolyForm Noncommercial 1.0.0
