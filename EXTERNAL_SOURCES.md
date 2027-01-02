# External sources

Every source outside this repository that the build, the tests or the running service depends
on. A new source is agreed with the maintainers first; its row is added here in the
same change. Licences were read from each
module's own `LICENSE` file in the local module cache on 2026-10-02.

## Build and toolchain

| Source | Used for | Version / licence | Trust / pinning |
|---|---|---|---|
| Go module proxy (`proxy.golang.org`) and checksum database (`sum.golang.org`) | all modules | — | official; `go.sum` pins every module hash |
| Go toolchain | build and tests | `go 1.26.0` and `toolchain go1.26.11` (2026-11-02) in `go.mod`; BSD-3-Clause | the `toolchain` line pins the patch release |
| Docker Hub `golang:1.26.11` | build image (first stage) | BSD-3-Clause (Go), Debian | exact version tag, not by digest |
| Docker Hub `debian:trixie-20261020-slim` | runtime image (second stage; with `ca-certificates`, `tzdata` from Debian) | Debian (DFSG licences) | dated tag (published 2026-10-21), not by digest |
| `protoc` (protobuf-compiler) | generating `protoc/*.pb.go` | 29.3 (released 2025-01-08); BSD-3-Clause | pinned in `scripts/dev/generate.sh`; CI downloads the release zip `protoc-29.3-linux-x86_64.zip` from GitHub |
| `google.golang.org/protobuf/cmd/protoc-gen-go`, `google.golang.org/grpc/cmd/protoc-gen-go-grpc` | protobuf/gRPC code generation | v1.36.11 (2025-12-12), v1.6.2 (2026-05-07); BSD-3-Clause / Apache-2.0 | `go install …@vX.Y.Z` in CI, checked by `generate.sh` |
| `golang.org/x/vuln/cmd/govulncheck` | CI vulnerability report (reporting only) | v1.8.0 (2026-09-08); BSD-3-Clause (read from its `LICENSE`) | `go install …@v1.8.0` in CI |
| `actions/upload-artifact` | CI coverage artefact | v7.0.1 (2026-04-10); MIT | by SHA `043fb46d1a93c77aae656e7c1c64a875d1fc6a0a` |
| Trivy (`aquasecurity/trivy` release binary) | CI `security-scan.yml`: secrets in changed files, vulnerable dependencies, misconfigurations | 0.75.0 (2026-10-01); Apache-2.0 | SHA-256 checked in the workflow |
| OSV-Scanner (`google/osv-scanner` release binary) | CI `security-scan.yml`: vulnerable dependencies | 2.6.0 (2026-09-14); Apache-2.0 | SHA-256 checked in the workflow |
| Gitleaks (`gitleaks/gitleaks` release binary) | CI `security-scan.yml`: secrets in the new commits | 8.30.1 (2026-03-21); MIT | SHA-256 checked in the workflow |
| `actions/upload-artifact` v7.0.1, `actions/download-artifact` v8.0.1 (2026-03-11) in `security-scan.yml` | the poms of the sbt export between two jobs (unused here: no `build.sbt`) | MIT | by SHA `043fb46…`, `3e5f45b2cfb9172054b4087a40e8e0b5a5461e7c` |
| Trivy vulnerability/check databases, OSV database (osv.dev, deps.dev) | data the scanners fetch on every CI run | — | official; data, not pinned |
| `actions/checkout` v4.2.2 (2024-10-23), `actions/setup-java` v6.0.1 (2026-09-09) in `pr-checks.yml` and `security-scan.yml` (checkout also in `go-cache.yml`) | checkout; the JDK of the pom-resolve job | MIT | by SHA `11bd719…`, `de7274f…` |
| Apache Maven (release binary) and `org.apache.maven.plugins:maven-dependency-plugin` in `security-scan.yml` | resolves the poms before the dependency scan, so Trivy does not ask Maven Central | 3.9.11 (2025-07-12), 3.8.1 (2024-10-24); Apache-2.0 | Maven checked by SHA-512 in the workflow; the plugin by exact version |
| `actions/cache` v4.2.3 (2025-03-19), `sbt/setup-sbt` v1.5.11 (2026-09-24) in `security-scan.yml`; `actions/cache` (also `actions/cache/restore`) in `pr-checks.yml` and `go-cache.yml` | cache of the resolved poms; Go module and build cache of the PR checks; sbt for the pom export (unused here: no `build.sbt`) | MIT | by SHA `5a3ec84…`, `6158cb0…` |
| `actions/setup-go` in `pr-checks.yml` and `go-cache.yml` | Go toolchain for the PR test jobs | v7.0.0 (2026-07-16); MIT — Go 1.26.11 (2026-11-02), BSD-3-Clause | by SHA `b7ad1dad31e06c5925ef5d2fc7ad053ef454303e`; exact Go version |
| `github.com/99designs/gqlgen` (generator) | `graph/generated/` | MIT | same version as the runtime module |
| GitHub Actions in `docker-image.yml`: `actions/checkout@v4`, `actions/setup-go@v5`, `docker/metadata-action@v5`, `docker/login-action@v3`, `docker/build-push-action@v6`, `actions/attest-build-provenance@v1` | CI | MIT / Apache-2.0 | **by major tag** (#10) |
| GitHub Actions in `snyk.yml`: `actions/checkout` v4.2.2, `actions/setup-node` v4.1.0, `github/codeql-action/upload-sarif` v3.27.9; Snyk CLI from npm | SAST | MIT; Snyk CLI Apache-2.0 | by SHA; the Snyk CLI `snyk@1.1308.1` (2026-10-14) |
| GitHub Container Registry `ghcr.io/vfeeg-development/eegfaktura-energystore` | where CI publishes the image | AGPL-3.0 | tags per branch, `sha-…`, `latest` |

## Go modules (direct requirements in `go.mod`)

| Module | Used for | Version | Licence |
|---|---|---|---|
| `github.com/dgraph-io/badger/v4` | storage | v4.9.1 | Apache-2.0 |
| `github.com/eclipse/paho.mqtt.golang` | MQTT client | v1.5.1 | EPL-2.0 / EDL-1.0 (dual) |
| `github.com/99designs/gqlgen`, `github.com/vektah/gqlparser/v2` | GraphQL server | v0.17.49, v2.5.16 | MIT |
| `github.com/gorilla/mux`, `github.com/gorilla/handlers` | REST router, CORS | v1.8.1, v1.5.2 | BSD-3-Clause |
| `github.com/coreos/go-oidc/v3` | token verification | v3.11.0 | Apache-2.0 |
| `github.com/golang-jwt/jwt/v4` | claims types | v4.5.2 | MIT |
| `github.com/golang/glog` | logging | v1.2.5 | Apache-2.0 |
| `github.com/spf13/viper`, `github.com/spf13/cobra` | configuration, CLI | v1.19.0, v1.9.1 | MIT, Apache-2.0 |
| `github.com/xuri/excelize/v2` | Excel import/export | v2.11.1-0.20261003002531-6258dcebc4e2 (commit of 2026-10-03; temporary pin until v2.12.0) | BSD-3-Clause |
| `github.com/klauspost/compress` | faster deflate for the Excel export | v1.20.5 (2026-11-19) | BSD-3-Clause / Apache-2.0 / MIT (per directory; `flate` is BSD-3-Clause) |
| `github.com/sony/sonyflake` | id generation | v1.2.0 | MIT |
| `google.golang.org/grpc`, `google.golang.org/protobuf` | gRPC client to the backend's master data | v1.83.1, v1.36.11 | Apache-2.0, BSD-3-Clause |
| `github.com/stretchr/testify` | tests only | v1.11.1 | MIT |

Indirect modules are pinned by `go.mod`/`go.sum`; `go list -m all` lists them.

## Contract fixtures (tests only, M6)

| Source | Used for | Licence | Pinning |
|---|---|---|---|
| eegfaktura-web `src/service/energy.service.ts`, `graphql-query.ts` | `contract/testdata/web/` | AGPL-3.0 | commit and sha256 in `contract/testdata/README.md` |
| eegfaktura-v3 `EnergyStoreClient.kt`, `EnergyStoreWire.kt`, `cr-msg-history.json`; `CrMessage.kt` (derived fixture) | `contract/testdata/v3/` | AGPL-3.0 | as above |
| eegfaktura-backend `proto/masterdata.proto` | hand-written field list `contract/testdata/backend/` | no LICENSE file — not copied | commit `f4974b2` |

## Runtime services

| Service | Used for | Where configured |
|---|---|---|
| Keycloak (realm `EEGFaktura`, clients `at.ourproject.vfeeg.app` / `.api`) | token verification (discovery and keys at start), password grant for `/query/*` | `keycloak.json` / `KEYCLOAK_CONFIG` |
| MQTT broker (Mosquitto in the platform) | energy ingest (`mqtt.energySubscriptionTopic`), `cr_msg_history` replies | `config.yaml` `mqtt.*` |
| eegfaktura-backend gRPC (`services.master-server`) | active metering points (`protoc/masterdata.proto`) | `config.yaml` |
| eegfaktura-backend REST `GET /participant` (`services.backend-api`) | a member's own metering points and their participation windows (the member's token is forwarded; `meters[].meteringPoint`, `status`, `registeredSince`, `participantState.activeSince`/`inactiveSince`) | `config.yaml` |
| Persistent volume | Badger data (`persistence.path`, about 1.2 TB in production, 2026-09 figure) | deployment |

## Test data

| Source | Used for | Note |
|---|---|---|
| `test/*.xlsx`, `test/*.json` | Excel and report tests | in the repository; origin of the real-looking files not recorded |
| generated in the test | `mqttclient.TestMassImport` | three days built by `internal/testsupport.CrMsg` (was `../energy-mass-test-data.json`, in no repository, `known-errors.md` #5) |
| `scenario/testdata/v3world/crmsg.jsonl.gz` | scenario S13 (`s13_v3world_test.go`) | CR_MSG payloads generated by eegfaktura-v3's `energy-mock` (AGPL-3.0, same organisation, commit `0b785d2`, seed 7), recorded off a local broker 2026-10-08, decoded; fictional data; sha256 `ce7fd35105b7a71d…`; provenance and refresh in `testdata/v3world/README.md` |
