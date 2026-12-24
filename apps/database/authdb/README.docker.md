# jdwlabs/authdb

PostgreSQL image with **jdwlabs auth schema** initialization scripts.

![Docker Image Version](https://img.shields.io/docker/v/jdwlabs/authdb?sort=semver)
![Docker Image Size](https://img.shields.io/docker/image-size/jdwlabs/authdb/latest)
![Docker Pulls](https://img.shields.io/docker/pulls/jdwlabs/authdb)

## What it is

A `postgres:18.4` image that bundles the jdwlabs auth database bootstrap. The SQL in
`/docker-entrypoint-initdb.d/` runs on first startup against an empty data directory,
creating the schema and seed data the `jdwlabs/usersrole` backend expects.

## Quick start

```bash
docker run -p 5432:5432 \
  -e POSTGRES_USER=jdw \
  -e POSTGRES_PASSWORD=change-me \
  -e POSTGRES_DB=jdw \
  jdwlabs/authdb:latest
```

The init scripts only run when the data volume is empty (standard Postgres behavior).

For persistence, mount the volume at `/var/lib/postgresql` (not the pre-18
`/var/lib/postgresql/data` path — the container refuses to start with anything
mounted there). A data directory initialized by an older major version is not
usable by this image; since the contents are pure seed data, delete the volume
and let the init scripts recreate it.

## Exposed ports

| Port   | Purpose    |
| ------ | ---------- |
| `5432` | PostgreSQL |

## Environment variables

| Name                     | Default            | Purpose                  |
| ------------------------ | ------------------ | ------------------------ |
| `POSTGRES_USER`          | `default_user`     | superuser name           |
| `POSTGRES_PASSWORD`      | `default_password` | superuser password       |
| `POSTGRES_DB`            | `jdw`              | database created on init |
| `AUTHDB_SYSTEM_PASSWORD` | unset              | enables system sign-in   |

Override the defaults in any non-local environment.

## System account

`system@jdwlabs.com` owns the seed data and cannot sign in by default. To use it
for local development, pass a password when the data directory is first created:

```bash
read -rs AUTHDB_SYSTEM_PASSWORD && export AUTHDB_SYSTEM_PASSWORD
docker run -p 5432:5432 -e AUTHDB_SYSTEM_PASSWORD jdwlabs/authdb:latest
```

The sign-in services require at least 8 characters with upper case, lower case,
a digit and a symbol, and only the first 72 bytes count. The variable stays
readable through `docker inspect`, and by any database superuser while the
container runs, so never reuse a real password.

Older images seeded a fixed password, which is public. A volume or database
created from one keeps it until the password is changed or the data is recreated.

## Tags

| Tag         | Meaning                        |
| ----------- | ------------------------------ |
| `latest`    | most recent release            |
| `{version}` | specific semver (e.g. `1.2.3`) |

## Source & license

Source: <https://github.com/jdwlabs/apps>
License: PolyForm Noncommercial 1.0.0
