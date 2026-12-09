# Imagebuilder Job Template Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Replace hand-built imagebuilder Job policy with a builder-owned, values-overridable YAML JobTemplate.

**Architecture:** `charts/builder/files/job.yaml` supplies the default static Job. `config.jobTemplate` overrides it through a builder-owned ConfigMap mounted at `/etc/builder/job.yaml`. Go loads a deep copy and injects only dynamic image, metadata, and environment values.

**Tech Stack:** Go, Kubernetes batch/core APIs and YAML decoder, Helm `.Files.Get`/`tpl`, testify.

**Spec:** `docs/specs/2026-12-09-job-template-design.md`

## Global Constraints

- All static Job/Pod policy comes from the template; only image and per-build dynamic values are injected.
- No legacy aliases for TTL, pull policy, or builderPodNodeSelector.
- Do not modify imagebuilder for this feature.
- Do not hardcode registry or codename values.
- Preserve the existing privileged security context and imagebuilder-config runtime mount through the template.
- Fail before Job creation on invalid template/YAML or non-positive deadline.

## Review Focus

- Full-template overrides must not lose required volume/container structure.
- Template mutation must not leak between builds; use DeepCopy.
- Dynamic env handling must preserve current registry/storage/global/debug behavior.
- Client wait must be at least the Job deadline.
- Resource limits need real nested-Podman cgroup verification, not assumed coverage.

---

### Task 1: Chart-owned Job Template

**Files:**
- Create: `charts/builder/files/job.yaml`
- Create: `charts/builder/templates/builder-configmap.yaml`
- Modify: `charts/builder/values.yaml`
- Modify: `charts/builder/templates/builder-deployment.yaml`
- Create: `testdata/bin/test-job-template`
- Modify: `.woodpecker/chart.yaml` (run the chart contract test before packaging)

**Interfaces:**
- `config.jobTemplate` is an optional complete YAML string.
- ConfigMap `builder-config` exposes `job.yaml` at `/etc/builder/job.yaml` in the builder Deployment.

- [ ] **Step 1: Write failing chart tests**
  Add tests/checks proving default `.Files.Get` usage, custom `tpl` override, and the read-only `/etc/builder` mount. The default template contains deadline 3600, TTL 21600, resources, security context, and imagebuilder-config mount.
- [ ] **Step 2: Run chart checks RED**
  Confirm the files/mount do not exist or render before implementation.
- [ ] **Step 3: Implement the template and chart wiring**
  Follow controller's values/Files.Get pattern and add no legacy aliases.
- [ ] **Step 4: Run Helm verification and commit**
  Run `helm dependency build charts/builder`, then Helm lint plus default/custom renders, inspect the resulting ConfigMap and Deployment, and commit `feat(builder): add imagebuilder job template`.

### Task 2: Template Loading and Dynamic Job Construction

**Files:**
- Create: `pkg/gitreceive/job_template.go`
- Create: `pkg/gitreceive/job_template_test.go`
- Modify: `pkg/gitreceive/k8s_util.go`
- Modify: `pkg/gitreceive/k8s_util_test.go`
- Modify: `pkg/gitreceive/build.go`
- Modify: `pkg/gitreceive/config.go`
- Modify: `pkg/gitreceive/build_test.go` if old node-selector tests need removal

**Interfaces:**
- `loadImagebuilderJobTemplate(path string) (*batchv1.Job, error)`.
- `newImagebuilderJob(template *batchv1.Job, input imagebuilderJobInput) (*batchv1.Job, error)` uses a deep copy and sets only dynamic fields.
- `build()` reads `/etc/builder/job.yaml` and uses `max(BuilderPodWaitDuration, activeDeadlineSeconds)` for both pod waits.

- [ ] **Step 1: Add failing loader/constructor tests**
  Cover valid YAML, invalid YAML, zero/multiple containers, non-positive deadline, static resources/security/TTL preservation, dynamic image/env/labels, deep-copy isolation, and wait/deadline max behavior.
- [ ] **Step 2: Run Go tests RED**
  Confirm the new loader/interfaces are absent.
- [ ] **Step 3: Implement template-driven construction**
  Remove direct TTL/pull-policy/nodeSelector construction and use the template. Preserve all dynamic env and ConfigMap mount behavior.
- [ ] **Step 4: Run full verification and commit**
  Run `make bootstrap test test-cover`, inspect the diff, then commit `refactor(builder): build jobs from template`.

### Task 3: Real Behavior and Review

**Files:**
- Update test documentation if required by the final test layout.

- [ ] **Step 1: Verify real Job fields**
  Deploy with the default template and inspect a generated Job's resources, deadline, TTL, image, env, and volumes.
- [ ] **Step 2: Verify override and timeout**
  Render/deploy a short deadline through `config.jobTemplate`, confirm a stuck build is terminated and TTL can clean it; inspect nested Podman cgroup coverage for the resource limits.
- [ ] **Step 3: Final review**
  Run `git diff --check`, request a fresh whole-branch review, and address Critical/Important findings with regression tests.
