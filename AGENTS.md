# Working on knock

This file says how to work on knock's code. `README.md` says what knock
is and how to install it, `skills/` says how to use it, and
`plans/00-design.md` is the design.

Plans are in `plans/`. Read `plans/README.md` before you add, build, or
close one.

## Commands

```sh
make test                 # gofmt, untested packages, go vet, go test -race, the alert rules' tests, and the coverage gate
make e2e                  # k3s in Docker, knock built from this checkout; needs Docker and kubectl
make coverage-report      # coverage.html from the profile that the gate measured
prek run --all-files      # the pre-commit hooks, which include make test-go
claude plugin validate .  # the plugin manifests
docker buildx bake --load # the release image, built on a workstation
```

`make test` runs every check that CI runs, except the e2e job, which is
`make e2e`. CI also builds the [kustomize](https://kustomize.io/) base with
`kubectl kustomize deploy`.

## Layout

knock is one flat `package main`, with files grouped by prefix. The
parts are the ones that `plans/00-design.md` names:

- `api_*.go`: the resources, as Go types that mirror the CRDs in
  `deploy/*-crd.yaml`. The CRD YAML is written by hand, and
  `api_crd_test.go` checks it.
- `expand.go`: the expansion of a Knock's requests across its hosts,
  its paths, and the Entrances, with each template run.
- `reconcile*.go`, `status.go`: the controller's reconcile loop.
- `probe*.go`: the prober and its schedule.
- `metrics.go`: every series, including the ones the alerts read.
  `deploy/monitoring/` contains the `PodMonitor` and the
  `PrometheusRule`.
- `leader.go`: the election, through a `Lease`.
- `kube_*.go`: the Kubernetes API client, written against the HTTP API
  without [client-go](https://github.com/kubernetes/client-go). These files started as copies of
  [healthchecks-operator](https://github.com/chrisguidry/healthchecks-operator)'s.
  `kube_store.go` stays identical to the copies in healthchecks-operator
  and [redis-operator](https://github.com/chrisguidry/redis-operator),
  apart from `rejections`.

Other directories:

- `deploy/` is the kustomize base, and `deploy/monitoring/` is the
  component that adds the monitoring. `deploy/examples/` has one file
  of each kind, and `api_crd_test.go` validates them against the CRDs.
- `e2e/` is the end-to-end test that `make e2e` runs.
- `skills/` is the usage documentation, as [Agent Skills](https://agentskills.io/).
  `.claude-plugin/` and `plugin.json` make the repository a plugin
  marketplace for them.

## Tests

Tests run against fakes of the real servers: `kube_server_test.go` for
the Kubernetes API, and `httptest` servers for the sites a request
reaches. Use them. Do not add mocks.

The alert rules in `deploy/monitoring/prometheusrule.yaml` have
[promtool](https://prometheus.io/docs/prometheus/latest/configuration/unit_testing_rules/)
tests in `deploy/monitoring/rules_test.yaml`. `api_rules_test.go` runs
them on the promtool that `make test` downloads and pins, and skips them
under a bare `go test`. A change to a rule's `expr` or annotations
changes its tests in the same commit.

A change to a kind changes its Go type, its CRD, and the skill that
describes it: `skills/check-a-site/` for a field, and
`skills/troubleshoot/` for a condition, a series, or an alert.

## Privacy

This repository is public. Use `example.com`, `example.net`, and the
documentation address ranges in examples and tests. Keep the names of
real hosts and services out of it.

## How work lands

The owner pushes to `main`, and the history is linear. `main` requires
the `All checks passed` job of `ci.yaml` from everything but an admin's
own push. A pull request, such as one from
[Dependabot](https://docs.github.com/en/code-security/dependabot) with auto-merge
on, merges once CI passes. CI runs on each push to `main` and each pull
request.

## Releases

Versions are calendar versions, `yyyy.mm.dd-nnn`, where `nnn` is a
three-digit serial within the day, starting at `001`. Run
`git tag -l "$(date +%Y.%m.%d)-*"` and take the next number. A tag is
the bare version, lightweight, not annotated.

A pushed tag is a release. The tag is the only place a version is
written, and there is no version file. The first release is one tag,
such as `git tag 2026.11.27-001 && git push origin 2026.11.27-001`.
Before it, a development build counts from `0000.00.00-000`.

On a tag, `release.yaml` waits for the `ci.yaml` run of the same commit
to pass. Then it runs `docker buildx bake --push`, which pushes
`ghcr.io/chrisguidry/knock` under the version and under `:latest`, with
provenance and an SBOM. It also pushes `deploy/` as
`ghcr.io/chrisguidry/knock-deploy` at the same version.

`docker-bake.hcl` sets the image's platforms, tags, OCI labels, and
annotations, so `docker buildx bake --load` on a workstation builds the
same image. Change a label or an annotation in that file, not in the
`Dockerfile`.

A push to `main` is a development build, versioned from the most recent
release tag plus a suffix: `2026.11.27-001-dev-003-abcdef01` is three
commits past `2026.11.27-001`, at commit `abcdef01`. A development build
never moves `:latest`.
