# System Architecture

## Overview

jdwlabs is a micro-frontend + microservice platform. Angular apps are independently deployed MFE remotes loaded at runtime by a shell container. Backend services (Go, Spring Boot) expose REST APIs consumed by Angular data-access libs.

## Service Map

```mermaid
graph TD
    subgraph MFE["Module Federation (Browser)"]
        container["container\nAngular Shell"]
        authui["authui\nAngular Remote"]
        rolesui["rolesui\nAngular Remote"]
        usersui["usersui\nAngular Remote"]
    end
    subgraph Backend["Backend Services"]
        usersrole["usersrole\nSpring Boot"]
        servicediscovery["servicediscovery\nGo"]
    end
    authdb[("authdb\nPostgreSQL")]

    container --> authui & rolesui & usersui
    authui & rolesui & usersui -->|HTTP REST| usersrole & servicediscovery
    usersrole --> authdb
```

## Nx Project Graph

- **Angular apps** (`type:app`, `framework:angular`) depend on Angular libs in their own scope + `scope:shared`
- **Angular libs** are layered: feature → ui + data-access + util; data-access → util; ui → util
- **Go and Spring Boot** projects are independent — no cross-language TypeScript imports
- **Module federation:** built on `@module-federation/enhanced` through the `tools/module-federation` helper (project `module-federation-shared`, an implicit dependency of all four frontends). `container` has no build-time remotes; it registers them at runtime from `servicediscovery` (`GET /api/remotes`, base URL in `src/config.json`), falling back to `src/module-federation.manifest.json`

Run `pnpm exec nx graph` to visualise the live project dependency graph.

## Helm Charts

Each deployable app has a Helm chart in `charts/<app-name>/`. Chart versions (`appVersion`) are bumped automatically on release by the shared `bump-app-version` action from `jdwlabs/.github`, for projects tagged `delivery:chart`.

## CI/CD Flow

```mermaid
flowchart LR
    PR["PR opened"]
    PR --> fmt["format:check"]
    PR --> cl["commitlint"]
    fmt & cl --> lint["lint + test\naffected"]
    lint --> build["build\naffected"]

    merge["Merge to main"]
    merge --> rel["nx release job\n(version, changelog, tags)"]
    rel --> deliver["deliver matrix\n(Docker, Helm, E2E)"]
    deliver --> e2e["E2E dispatch"]
```
