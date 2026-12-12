# Imagebuilder Job Template Design

## Intent

Make builder's imagebuilder Job construction template-driven while isolating source-storage credentials, long-lived registry credentials, and the application build. Static Job/Pod policy lives in a builder-owned YAML template; application builds inject only dynamic identity, one image reference for every role, role-appropriate environment values, and short-lived gateway credentials.

## Template ownership, rendering, and migration

- Default template: `charts/builder/files/job.yaml`.
- Optional full-template override: `config.jobTemplate` in `charts/builder/values.yaml`.
- `charts/builder/templates/builder-configmap.yaml` renders `builder-config` with `job.yaml`. Both the override and the default file are processed with `tpl`; the default file uses helpers for the same storage/registry Secret sources as builder's Deployment.
- `builder-deployment.yaml` mounts `builder-config` read-only at `/etc/builder`; the application reads `/etc/builder/job.yaml`.
- **Breaking migration:** a legacy single-container `config.jobTemplate` is not compatible. Helm rejects an override that does not contain two init containers and one main container. Go additionally validates exact role names, commands, native-sidecar policy, probes, images, mounts, public config items, and environment isolation before creating a Job. Migrating an override therefore means adopting the complete three-role contract below, not merely renaming its container.
- No imagebuilder or registry repository/chart changes are owned by builder.

## Three-role static policy

The template sets `backoffLimit=0`, `activeDeadlineSeconds=3600`, `ttlSecondsAfterFinished=21600`, pod `restartPolicy=Never`, `automountServiceAccountToken=false`, `imagePullPolicy=Always`, the existing privileged build security context, and build resource requests/limits.

Resources default to requests `250m/512Mi/2Gi` and limits `4 CPU/8Gi/20Gi` (CPU, memory, ephemeral storage). These remain full-template settings rather than separate values fields.

Exactly three roles use the same dynamically selected imagebuilder image. Each explicitly starts `init-stack` and uses `/bin/sh -c` with an `exec /imagebuilder/prebuild ...` chain:

| Role | Kubernetes type | Role command | Environment and mounts |
|---|---|---|---|
| `drycc-imagebuilder-source` | First, regular init container | `/imagebuilder/fetch-source` | `TAR_PATH` and storage configuration only; writable `/workspace`; no image output, registry, gateway, or application-global values |
| `drycc-imagebuilder-registry` | Second init container, native sidecar with `restartPolicy: Always` | `/imagebuilder/registry` | Original `IMAGE_NAME`, registry location/host/upstream credentials, loopback `GATEWAY_HOST`, random gateway credentials; no source workspace or storage values |
| `drycc-imagebuilder` | Only main container | `/imagebuilder/build` | Prepared `/workspace`, original `IMAGE_NAME`, stack/registry location, public application globals and build config, the same gateway credentials; no `TAR_PATH`, storage values, upstream registry credentials, or real `auths.json` |

The source workspace is one `emptyDir` shared only by source and build. No role shares a `HOME` or `/tmp` volume. The gateway cannot mount the workspace. Its only optional mount is the public `drycc-registry-tls` Secret's `ca.crt`, read-only at `/etc/imagebuilder/tls`, for on-cluster use. The on-cluster upstream remains `https://drycc-registry:5000`; release image naming does not change.

The build's read-only `imagebuilder-config` mount selects only the public `buildpacks`, `lifecycle`, and `registries.conf` ConfigMap items. The real `auths.json`, `images.json`, and other ConfigMap data are not projected into the Pod. Podman login creates a keychain containing only the per-Job gateway credential.

The gateway has startup and readiness exec probes. They authenticate to `http://${GATEWAY_HOST}/v2/` with `curl -s -o /dev/null`, without `curl -f`; either the normal 200 response or expected 401 challenge proves that the listener is serving. Native sidecar lifecycle lets Kubernetes stop the gateway after the main build terminates, so the gateway neither needs nor receives a completion signal from the build.

## Secret routing and dynamic Go interfaces

- `loadImagebuilderJobTemplate(path string)` parses and validates YAML using Kubernetes' existing YAML decoder.
- `imagebuilderJobInput` contains name, namespace, image, tar key, Git SHA, output image, builder env, app values, and debug.
- `newImagebuilderJob(template, input)` deep-copies the template, validates the three-role contract, and fills dynamic metadata, image, and role-specific environment fields.
- The same original `IMAGE_NAME` is assigned to gateway and build. On cluster, `GATEWAY_HOST` comes from the existing `DRYCC_REGISTRY_PROXY_HOST` contract and must match the loopback authority in `IMAGE_NAME`. Off cluster, the rendered template supplies the loopback gateway address. `REPO_PREFIX` and `IMAGE_TAG` are not Job inputs.
- Gateway username and password are independent cryptographically random 256-bit values per Job, encoded with raw URL-safe base64. Only gateway and build receive them, with identical values.
- Existing storage and registry sources remain `secretKeyRef`s: external platform settings use `builder-secret`; internal storage credentials use `storage-creds`; internal registry credentials use `registry-secret`. Builder environment values do not overwrite those references. Long-lived access/secret keys and registry username/password require a template Secret reference instead of being copied into `EnvVar.Value`.
- Application global values are emitted only to build. Platform storage, upstream registry, source, output-image, and gateway names are reserved and cannot be injected through application globals. Other application values remain literal and are redacted from debug Job output.
- `build()` computes the client wait as `max(BuilderPodWaitDuration, activeDeadlineSeconds)` so the client cannot time out before the Job's actual deadline.

## Operation and diagnostics

Build logs explicitly select the `drycc-imagebuilder` container. Terminal handling identifies source, gateway, and main-container exit codes without dereferencing a missing terminated state. A successful main/source result tolerates native-sidecar teardown; a missing main terminal status is never accepted as success.

The debug Job representation deep-copies the Job and redacts every literal environment value before JSON formatting. Secret references remain visible for diagnosis, but gateway credentials, application values, storage/registry values, tar paths, and image names are not printed as literal environment values.

## Verification

- Unit tests cover default/override structure, legacy rejection, named roles and commands, identical role images, workspace/CA/config isolation, Secret-ref preservation and routing, build secret absence, random credential properties, loopback/image agreement, log selection, terminal statuses, debug redaction, deep-copy behavior, and wait/deadline alignment.
- Chart tests render internal and external storage/registry sources, inspect each role separately, verify the public-only ConfigMap projection and conditional CA, render a migrated override, and reject a legacy single-container override.
- Run focused and full Go tests plus `testdata/bin/test-job-template`. A real cluster build must additionally verify sidecar startup, main log streaming, native-sidecar completion, source/gateway failure diagnostics, and that the pushed release retains its expected image name.
- `testdata/bin/test-imagebuilder-credential-isolation --self-check` is the chart-side CI assertion. It renders the three-role contract and rejects the legacy single-container shape without attempting privileged builds on the chart runner. Focused controls and mutations also prove that the runtime assertions reject an HTTP-to-HTTPS canary observation, missing previous-image SBOM restoration or app-layer reuse, an unauditable cleanup log, and nonzero cleanup counts.
- `testdata/bin/test-imagebuilder-credential-isolation --run` is the explicit real-Kubernetes acceptance path. It requires `REGISTRY_REPO`, `IMAGEBUILDER_REPO`, locally available reviewed registry/imagebuilder images, and an isolated Minikube profile/context (override `KUBE_CONTEXT` and `MINIKUBE_PROFILE` together when needed). `ACCEPTANCE_RESULTS` selects a new evidence directory. The harness loads only run-unique images, installs the reviewed registry chart in a new temporary namespace, serves disposable source archives and credentials, constructs Jobs through `newImagebuilderJob`, and uses `IfNotPresent` only for those preloaded test images. Wrong-CA acceptance validates a deliberate plaintext HTTP canary and then requires zero canary matches in a separate wrong-CA-only registry log window; second-build acceptance requires SBOM restoration and complete app-layer reuse before recording PASS. EXIT cleanup removes its Jobs with the namespace, stops port-forwards and temporary containers, removes loaded run-unique images and their node-side Minikube cache archives, redacts per-Job gateway values from preserved JSON, and deletes private keys/auth files even on failure. Independent post-cleanup queries preserve every command, raw output, return code, and zero/no-match count for the namespace, port-forwards, temporary containers, local and loaded images, run work directory, and node archive caches. The harness never reads existing platform Secrets or publishes fixtures to an external registry.
- Integrated acceptance on `lvm-mn` Kubernetes v1.34.3/containerd 2.3.4 passed all 24 required rows with the real constructor and reviewed images/chart. This included source/gateway readiness, container and buildpack builds, runsc, multi-ptype, latest/cache and previous-image restoration/reuse, success/failure native-sidecar completion, main-container log selection, role-scoped Secret absence, repository-scoped authorization, canary-verified wrong-CA/no-fallback behavior, unchanged release naming, fresh-pull RUN content, ordinary registry upgrade certificate reuse, and independently audited complete cleanup. The full matrix and unexecuted coverage are recorded in imagebuilder's `docs/plans/2026-12-12-imagebuilder-credential-isolation-results.md`; authoritative evidence is `/tmp/opencode/imagebuilder-credential-isolation-task4/run18/`.
