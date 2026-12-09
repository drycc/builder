# Imagebuilder Job Template Design

## Intent

Make builder's imagebuilder Job construction template-driven. Static Job/Pod policy lives in a builder-owned YAML template; application builds only inject dynamic identity, image, and environment values.

## Template ownership and rendering

- Default template: `charts/builder/files/job.yaml`.
- Optional full-template override: `config.jobTemplate` in `charts/builder/values.yaml`.
- `charts/builder/templates/builder-configmap.yaml` renders `builder-config` with `job.yaml`: use `tpl .Values.config.jobTemplate .` when non-empty, otherwise `.Files.Get "files/job.yaml"`.
- `builder-deployment.yaml` mounts `builder-config` read-only at `/etc/builder`; the application reads `/etc/builder/job.yaml`.
- No imagebuilder repository/chart changes are needed.

## Default static policy

The template sets `backoffLimit=0`, `activeDeadlineSeconds=3600`, `ttlSecondsAfterFinished=21600`, `restartPolicy=Never`, `automountServiceAccountToken=false`, `imagePullPolicy=Always`, the existing privileged security context, and resource requests/limits. It also carries the existing imagebuilder-config volume and mount so the generated Job keeps its runtime configuration.

Resources default to requests `250m/512Mi/2Gi` and limits `4 CPU/8Gi/20Gi` (CPU, memory, ephemeral storage). All are changed by overriding the full template; no legacy field compatibility layer is retained.

## Go interfaces

- `loadImagebuilderJobTemplate(path string) (*batchv1.Job, error)` parses and validates YAML using Kubernetes' existing YAML decoder.
- `imagebuilderJobInput` contains name, namespace, image, tar key, Git SHA, output image, builder env, app values, and debug.
- `newImagebuilderJob(template *batchv1.Job, input imagebuilderJobInput) (*batchv1.Job, error)` deep-copies the template and fills only dynamic fields.
- Template validation requires exactly one container and a positive deadline. Invalid YAML or invalid template structure fails before Job creation.
- `build()` computes the client wait as `max(BuilderPodWaitDuration, activeDeadlineSeconds)` so the client cannot time out before the Job's actual deadline.

## Removed configuration paths

The template replaces direct TTL construction, pull-policy string conversion, and builderPodNodeSelector parsing. The old chart/env entries and their now-unused tests are removed rather than preserved as aliases.

## Verification

- Unit tests cover default/override rendering, template parsing, invalid input, deep-copy behavior, dynamic fields, static-field preservation, and wait/deadline alignment.
- Run `make bootstrap test test-cover`, Helm lint/template checks, and a real build Job inspection.
- Verify a deadline-expired Job is terminated and TTL-cleaned, and check whether nested Podman work is covered by the outer resource cgroup.
