# Drycc Builder — Agent Instructions

> Component of the Drycc Workflow platform. `../workflow/AGENTS.md` defines
> the platform-wide rules — Language, commit format, design and test
> discipline, the Controller API contract, CI-injected build variables
> (DEV_REGISTRY/CODENAME), and the integration architecture — and they
> apply in full here. This file adds only the rules specific to this
> repository; update it in the same commit that changes them.

## Project

The builder is primarily a git server that responds to `git push`es by
executing the `git-receive-pack` or `git-upload-pack` hook. It then archives
the pushed code into a tarball and starts a Kubernetes Pod to build it with
imagebuilder: a `Dockerfile` build, or a CNCF native buildpack build;
`DRYCC_STACK` selects the type (`buildpack` or `container`). Supported
off-cluster storage backends are GCS, AWS/S3, Azure, Swift, and Alibaba OSS.

## Build and Test

README commands: `make bootstrap` (fetch Go dependencies), `make build`,
`make test`. Makefile targets: `test-style` (lint), `test-unit`
(`go test --race ./...`), `test` (= both), `test-cover`, `build`,
`podman-build`, and `deploy`.
