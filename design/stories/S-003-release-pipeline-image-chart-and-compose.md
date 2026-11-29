---
id: S-003
title: Release pipeline, container image, Helm chart and compose example
capability: C-01
kind: infra
layer: L1
depends_on: [S-002]
covers: [C-01.FR-1, C-01.FR-9, C-01.FR-10, C-01.FR-11, C-01.FR-15, C-01.AC-2, C-01.AC-3, C-01.AC-5]
files_touched:
  - .goreleaser.yaml
  - Dockerfile
  - .github/workflows/release-please.yml
  - .github/workflows/release.yml
  - release-please-config.json
  - .release-please-manifest.json
  - deploy/helm/muster/Chart.yaml
  - deploy/helm/muster/values.yaml
  - deploy/helm/muster/values.schema.json
  - deploy/helm/muster/.helmignore
  - deploy/helm/muster/templates/_helpers.tpl
  - deploy/helm/muster/templates/deployment.yaml
  - deploy/helm/muster/templates/services.yaml
  - deploy/helm/muster/templates/serviceaccount.yaml
  - deploy/helm/muster/templates/ingress.yaml
  - deploy/helm/muster/templates/httproute.yaml
  - deploy/helm/muster/templates/pdb.yaml
  - deploy/helm/muster/templates/networkpolicy.yaml
  - deploy/helm/muster/templates/servicemonitor.yaml
  - deploy/helm/muster/templates/NOTES.txt
  - deploy/helm/muster/ci/all-options-values.yaml
  - deploy/compose/docker-compose.yml
  - deploy/compose/.env.example
  - Makefile
  - .github/workflows/ci.yml
  - .gitignore
  - CONTRIBUTING.md
  - AGENTS.md
  - .github/renovate.json5
acceptance:
  - "[C-01.FR-1, C-01.FR-9, C-01.AC-2] A release tag produces binaries for linux and darwin on amd64 and arm64, a multi-arch image ghcr.io/muster-io/muster whose amd64 and arm64 images pass `cosign verify` against the release workflow's identity, an SBOM attached to the release, and the chart oci://ghcr.io/muster-io/charts/muster."
  - "[C-01.FR-9] The image is distroless, runs as a non-root user and has `muster` as its entry point; the changelog of the release is written by release-please from conventional commits."
  - "[C-01.FR-10, C-01.AC-2] The chart installs from the OCI registry with only `existingSecret` set; without it, rendering fails with a message that the master keys are never generated."
  - "[C-01.FR-10] The chart defaults `image.tag` to its appVersion and `replicas` to 1, always creates the app, ingest and internal Services, renders Ingress, HTTPRoute, ServiceMonitor, NetworkPolicy and PodDisruptionBudget only when enabled, and `make helm-check` renders it with default and all-options values and validates both with kubeconform."
  - "[C-01.FR-11] CI scans the image with Trivy and fails on high and critical vulnerabilities that have a fix."
  - "[C-01.AC-3] `docker compose -f deploy/compose/docker-compose.yml config` passes, and the image the example references prints its version and commit with `muster version`."
  - "[C-01.FR-15, C-01.AC-5] The compose example sets a memory limit on the PostgreSQL container, and PostgreSQL started from it reports the example's `shared_buffers`, `work_mem` and `max_connections` instead of its built-in defaults."
verify: "make ci helm-check compose-check"
operator_attention: true
issue: 3
---

# S-003. Release pipeline, container image, Helm chart and compose example

## Scope

**IN**

- release-please keeps a release pull request open; merging it tags the release.
- goreleaser builds the binaries, the multi-arch distroless image, the SBOM and keyless cosign signatures; the release
  workflow publishes them and pushes the chart to the OCI registry.
- Trivy on the image in CI.
- The Helm chart skeleton with every value of C-01.FR-10 and its CI rendering checks.
- The docker-compose example with Muster and a memory-capped PostgreSQL.

**OUT**

- The init container that runs `muster migrate`, the probes and `MUSTER_MIGRATE_ON_START` in compose (S-006); the
  master key placeholder refusal (S-007). Until S-006 merges, a pod or a compose service starts the binary but it has
  nothing to serve.
- Chart alert rules and the dashboard (S-059); the nightly footprint measurement (S-004).

## Contracts

- **Names** (C-01.FR-1): image `ghcr.io/muster-io/muster`, chart `oci://ghcr.io/muster-io/charts/muster`.
- **Release flow** (C-01.FR-9): `.github/workflows/release-please.yml` keeps the release pull request with the
  changelog from conventional commits; merging it creates a draft release and the tag `vX.Y.Z`, which triggers
  `.github/workflows/release.yml`. It runs goreleaser (`.goreleaser.yaml`) into the draft: binaries for linux and darwin
  on amd64 and arm64 with `-ldflags` version and commit, the image per architecture plus the multi-arch manifest, an
  SPDX SBOM, keyless cosign signatures of the image digests (GitHub OIDC), checksums; then `helm package` and
  `helm push` of the chart with `version` set to the release and `appVersion` to its tag (image tags carry the `v`);
  then it publishes the release.
- **Image**: `Dockerfile` copies the goreleaser binary into `gcr.io/distroless/static-debian12:nonroot`; entry point
  `muster`, user `nonroot` (uid 65532), no shell.
- **Helm chart** (C-01.FR-10), main values:

  | Value | Default | Meaning |
  |---|---|---|
  | `image.repository`, `image.tag` | `ghcr.io/muster-io/muster`, the chart's `appVersion` | |
  | `replicas` | `1` | `2` is an option, together with `podDisruptionBudget.enabled` |
  | `existingSecret` | required | the Secret with the master keys, the database password or URL unless `database.existingSecret` names another Secret, and the bootstrap Admin password; rendering fails without it ("the master keys are never generated: create a Secret and set existingSecret") |
  | `masterKeysKey` | `secret-keys` | the Secret key with the master keys, mounted as a file and passed as `MUSTER_SECRET_KEYS_FILE` |
  | `database.host`, `.port`, `.name`, `.user`, `.sslmode`, `database.passwordKey` | — | plain values; the password is mounted from the Secret key and passed as `MUSTER_DATABASE_PASSWORD_FILE`; `database.urlKey` instead passes a whole `MUSTER_DATABASE_URL` from the Secret |
  | `database.existingSecret` | empty: `existingSecret` | the Secret that holds `database.passwordKey` or `database.urlKey`, such as CloudNativePG's `<cluster>-app`; the password then mounts from a volume of its own at `/etc/muster/database/` |
  | `database.sessionHost`, `.sessionPort` | unset | the session connection for PgBouncer installations |
  | `publicURL`, `ingestURL` | unset, unset | `MUSTER_PUBLIC_URL`, `MUSTER_INGEST_URL`, set only when given; Muster requires `MUSTER_PUBLIC_URL` at startup, but rendering does not, so the chart renders with only `existingSecret` |
  | `bootstrapAdmin.email`, `bootstrapAdmin.passwordKey` | unset | `MUSTER_BOOTSTRAP_ADMIN_EMAIL`, `MUSTER_BOOTSTRAP_ADMIN_PASSWORD_FILE` |
  | `ingress.*`, `httpRoute.*` | disabled | expose the app and ingest Services separately |
  | `serviceMonitor.enabled`, `networkPolicy.enabled`, `podDisruptionBudget.enabled` | false | objects a cluster may lack render only when enabled |
  | `extraObjects` | `[]` | extra manifests rendered into the release through `tpl`, each a document of its own, such as the ExternalSecret or SealedSecret that produces `existingSecret` |

  The app, ingest and internal Services always exist. The chart has no chart dependencies and no PostgreSQL (ADR-0006).
- **Chart checks**: `make helm-check` runs `helm lint`, `helm template` with the default values plus an
  `existingSecret`, and with every `ci/*-values.yaml`, and validates the output with kubeconform (including the
  Gateway API and ServiceMonitor schemas); CI runs it on every pull request.
- **Compose example** (`deploy/compose/`): services `postgres` (PostgreSQL 17) and `muster` (the released image).
  PostgreSQL gets a container memory limit and its settings on the command line — `mem_limit: 768m`,
  `shared_buffers=32MB`, `work_mem=2MB`, `maintenance_work_mem=32MB`, `max_connections=30` — sized for evaluation and
  small installations, checked on 8 CPUs while building up to 118,000 Alert Groups and under light load: 30 minutes
  after an upgrade from 0.1.4 to 0.2.0 with migrations at 52,000, and 10 minutes at 118,000 (the starting value
  `160m` lost PostgreSQL processes to the OOM killer at 50,000); the nightly load test reports the footprint of NFR-3
  with them (P-43) and fails when the kernel kills a PostgreSQL process, at its own 1,000 Alert Groups; the weekly
  `compose-dataset` workflow fails on such a kill, and on a failed request outside the restart, with 50,000 Alert
  Groups through an upgrade from an earlier release with migrations.
  `.env.example` holds the master key placeholder that S-007 refuses and the bootstrap Admin; `make compose-check` runs
  `docker compose config`.
- **Trivy** (C-01.FR-11): CI builds the image with goreleaser's snapshot mode and scans it; high and critical
  vulnerabilities with a fix fail the job.

## Steps

1. Add the Dockerfile and `.goreleaser.yaml`. Check: `goreleaser release --snapshot --clean` produces four binaries and
   two images, and `docker run --rm <snapshot image> version` prints the version and commit.
2. Add the release-please configuration and both release workflows. Check: after merging a conventional commit to
   `master`, release-please opens a release pull request with the changelog entry.
3. Add the Trivy job. Check: the job runs on a pull request and reports the scanned image.
4. Write the chart. Check: `make helm-check` passes; rendering without `existingSecret` fails with the message above.
5. Write the compose example. Check: `make compose-check` passes and the PostgreSQL settings are reported as in
   Verification.
6. Operator: allow the release workflow to push to GHCR, then cut a pre-release (for example `v0.0.1-rc.1`). Check: the
   published artifacts pass the checks of Verification.

## Verification

```sh
make helm-check && echo ok
# ok
helm template muster deploy/helm/muster --set publicURL=https://muster.example.org; echo "exit=$?"
# Error: ... the master keys are never generated: create a Secret and set existingSecret
# exit=1

make compose-check && echo ok
# ok
cp deploy/compose/.env.example deploy/compose/.env
docker compose -f deploy/compose/docker-compose.yml up -d postgres
docker compose -f deploy/compose/docker-compose.yml exec postgres \
  psql -U muster -Atc "SHOW shared_buffers; SHOW work_mem; SHOW maintenance_work_mem; SHOW max_connections"
# 32MB
# 2MB
# 32MB
# 30
docker inspect -f '{{.HostConfig.Memory}}' "$(docker compose -f deploy/compose/docker-compose.yml ps -q postgres)"
# 805306368

goreleaser release --snapshot --clean
docker run --rm ghcr.io/muster-io/muster:v<snapshot version>-amd64 version
# muster 0.0.1-SNAPSHOT-<sha> (commit <sha>)
```

After the operator's pre-release tag:

```sh
cosign verify ghcr.io/muster-io/muster:v0.0.1-rc.1 \
  --certificate-identity-regexp 'https://github.com/muster-io/muster/.github/workflows/release.yml@refs/tags/v.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com > /dev/null && echo verified
# verified        (repeated with the amd64 and arm64 digests from `docker manifest inspect`)
docker run --rm ghcr.io/muster-io/muster:v0.0.1-rc.1 version
# muster 0.0.1-rc.1 (commit <sha>)
kubectl create namespace muster && kubectl -n muster create secret generic muster \
  --from-literal=secret-keys="$(openssl rand -base64 32)" --from-literal=database-password=x
helm install muster oci://ghcr.io/muster-io/charts/muster --version 0.0.1-rc.1 -n muster \
  --set existingSecret=muster --set publicURL=https://muster.example.org --set database.host=db
kubectl -n muster get deploy,svc
# deployment.apps/muster ... service/muster-app, service/muster-ingest, service/muster-internal
```

The GitHub release lists the four archives, the checksums, and an SBOM per archive.

## Open questions

1. The first published version: a pre-release `v0.0.1-rc.1` exercises the pipeline without promising anything. The
   operator decides when the first real release (`v0.1.0`) is cut. **Resolved:** no tags, releases or pre-releases
   until L1 is complete; the first release is `v0.1.0` (`initial-version` in `release-please-config.json`), and the
   release pull request stays open until then. Every commit on `master` is published as a development image
   `ghcr.io/muster-io/muster:sha-<7 hex digits>`, with the floating tag `edge` on the newest, by
   `.github/workflows/edge.yml`; these images are unsigned and are not releases. `latest` will follow the newest
   release.

## Notes

- Suggested commit: `build: add release pipeline, container image, Helm chart and compose example`.
- `operator_attention: true` — GHCR permissions, the first tag and the kind cluster for the install check, and a
  GitHub App for release-please (variable `RELEASE_PLEASE_APP_CLIENT_ID`, secret `RELEASE_PLEASE_APP_PRIVATE_KEY`),
  because a tag created with `GITHUB_TOKEN` starts no workflow.
- How the footprint is measured stays provisional (P-43): S-004's nightly load test reports it with the compose
  example's values. The values themselves were sized for at least 100,000 Alert Groups (C-01.FR-15) and checked with
  up to 118,000, not against that footprint; changing them changes the compose file, the expected values of CI's compose-check job and
  the database page of the install guide together.

## Coverage

| ID | Covered | Note |
|---|---|---|
| C-01.FR-1 | partial | image and chart names; repository and module are S-001 |
| C-01.FR-9 | full | |
| C-01.FR-10 | full | the startup probe and the init container of C-02 are S-006 |
| C-01.FR-11 | partial | Trivy; the other scanners are S-002 |
| C-01.FR-15 | partial | the capped PostgreSQL; the nightly footprint measurement is S-004 |
| C-01.AC-2 | full | the pod becomes ready from S-006 on |
| C-01.AC-3 | full | |
| C-01.AC-5 | full | |
