# Apps

[![CI](https://github.com/jdwlabs/apps/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/jdwlabs/apps/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/License-PolyForm%20NonCommercial%201.0-blue)](https://polyformproject.org/licenses/noncommercial/1.0.0/)

The application code of jdwlabs in one Nx monorepo: Angular micro-frontends loaded at runtime, Go services, and the tools that watch the self-hosted cluster they run on.

## What's inside

| Path             | Contents                                                                                                                                                                                                                            |
| ---------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `apps/frontend/` | `container`, the shell, and the `authui`, `usersui` and `rolesui` remotes it loads through Module Federation                                                                                                                        |
| `apps/backend/`  | Go services: `identity-service`, `profile-service`, `servicediscovery`, `ai-sre-relay` and two Prometheus exporters; `usersrole` (Spring Boot), which the first two are replacing                                                   |
| `apps/database/` | `authdb`, the PostgreSQL image and schema of the auth database                                                                                                                                                                      |
| `apps/e2e/`      | Playwright suites: `platform-e2e` against mocked backends, `platform-live-e2e` against a deployed environment                                                                                                                       |
| `libs/`          | Shared code under `frontend` or `backend`, then by app or `shared`; frontend libs are split into `feature`, `data-access`, `ui` and `util`. The allowed imports are in [docs/conventions.md](docs/conventions.md#module-boundaries) |
| `tools/`         | Code that needs Nx to run: release, module federation, test helpers and workspace checks, plus the Docker dev agent                                                                                                                 |
| `scripts/`       | Shell scripts and the local Docker stack                                                                                                                                                                                            |

How the pieces talk to each other: [docs/architecture.md](docs/architecture.md).

## Quick start

You need Node.js, [pnpm](https://pnpm.io/), Go, JDK 21 and Docker. Details are in [docs/onboarding.md](docs/onboarding.md).

```bash
pnpm install --frozen-lockfile
export UR_JWT_SECRET_KEY=$(openssl rand -base64 32)   # usersrole signs tokens with it
docker compose -f scripts/docker/compose.yaml up -d   # local stack from published images

pnpm exec nx show projects                            # list everything
pnpm exec nx run <project>:<target>                   # e.g. container:build
pnpm exec nx affected -t lint test                    # check what you changed
pnpm exec nx graph                                    # see how projects connect
```

## Worth a look

- [`apps/backend/ai-sre-relay`](apps/backend/ai-sre-relay/README.md) - Turns each firing alert into an AI investigation, a Jira ticket and, within strict guards, a remediation pull request.
- [`apps/backend/servicediscovery`](apps/backend/servicediscovery/README.md) - Tells the shell which micro-frontends exist, so adding one needs no shell release.
- [docs/workflows.md](docs/workflows.md) - Independent releases per project, where the git tag is the only record of a version.

The licence allows noncommercial use only.

## Docs

- [Onboarding](docs/onboarding.md)
- [Architecture](docs/architecture.md)
- [Conventions](docs/conventions.md)
- [Workflows and releases](docs/workflows.md)
- [Theming](docs/theming.md)
- [Contributing](CONTRIBUTING.md)

## About jdwlabs

jdwlabs is a self-hosted platform on a self-hosted Kubernetes cluster, built in the open across four repositories:

- [infrastructure](https://github.com/jdwlabs/infrastructure) - Terraform and `talops`, which provision the machines and the Talos cluster
- [platform](https://github.com/jdwlabs/platform) - The GitOps platform on that cluster: tenants, shared services and policy
- [deployments](https://github.com/jdwlabs/deployments) - Helm charts and Argo CD configuration that deploy these apps
- **apps** (this repository) - The applications themselves, published as [Docker images](https://hub.docker.com/u/jdwlabs)
