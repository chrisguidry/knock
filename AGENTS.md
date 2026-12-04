# Working on knock

`README.md` says what knock is and how to install it, `skills/` says how
to use it, and `plans/00-design.md` is the design. This file is how to
work on the code.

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

`make test` runs every check CI runs, except the e2e job, which is
`make e2e`. CI also builds the kustomize base with
`kubectl kustomize deploy`.

## Layout

knock is one flat `package main`, with files grouped by prefix. The
parts are the ones that `plans/00-design.md` names:

- `api_*.go`: the resources. The Go types that mirror the CRDs in
  `deploy/*-crd.yaml`. The YAML is written by hand, and
  `api_crd_test.go` checks it.
- `expand.go`: the expansion. A Knock's requests crossed with its hosts,
  its paths, and the Entrances, with each template run.
- `reconcile*.go`, `status.go`: the controller. The reconcile loop,
  which keeps the probe schedule, the series, and each Knock's status in
  step with what the Knocks expand to.
- `probe*.go`: the prober and its schedule.
- `metrics.go`: every series, the ones the alerts read included, and
  `deploy/monitoring/`: the `PodMonitor` and the `PrometheusRule`.
- `leader.go`: the election, through a `Lease`.
- `kube_*.go`: the Kubernetes API client, written against the HTTP API
  with no client-go. These files started as copies of
  [healthchecks-operator](https://github.com/chrisguidry/healthchecks-operator)'s,
  and `kube_store.go` is kept the same as healthchecks-operator's and
  [redis-operator](https://github.com/chrisguidry/redis-operator)'s,
  apart from `rejections`.

Other directories:

- `deploy/` is the kustomize base, `deploy/monitoring/` the component
  that adds the monitoring, and `deploy/examples/` one file of each
  kind, which `api_crd_test.go` validates against the CRDs.
- `e2e/` is the end-to-end test that `make e2e` runs.
- `skills/` is the usage documentation, as Agent Skills, and
  `.claude-plugin/` and `plugin.json` make the repository a plugin
  marketplace for them.

## Tests

Tests run against fakes of the real servers: `kube_server_test.go` for
the Kubernetes API, and `httptest` servers for the sites a request
reaches. Use them. Do not add mocks.

The alert rules in `deploy/monitoring/prometheusrule.yaml` have promtool
tests in `deploy/monitoring/rules_test.yaml`. `api_rules_test.go` runs
them on the promtool that `make test` downloads and pins, and skips them
under a bare `go test`. A change to a rule's `expr` or annotations
changes its tests in the same commit.

A change to a kind changes its Go type, its CRD, and the skill that
describes it: `skills/check-a-site/` for a field, and
`skills/troubleshoot/` for a condition, a series, or an alert.

## Privacy

This repository is public. Use `example.com`, `example.net`, and the
documentation address ranges in examples and tests, and keep the names of
real hosts and services out of it.

## How work lands

The owner pushes to `main`, and the history is linear. `main` requires
the `All checks passed` job of `ci.yaml` from everything but an admin's
own push, so a pull request, such as one from Dependabot with
auto-merge on, merges once CI passes. CI runs on each push to `main` and
each pull request.

## Releases

Versions are calendar versions, `yyyy.mm.dd-nnn`, where `nnn` is a
three-digit serial within the day, starting at `001`. Run
`git tag -l "$(date +%Y.%m.%d)-*"` and take the next number. A tag is
the bare version, lightweight, not annotated.

A pushed tag is a release, and the tag is the only place a version is
written: there is no version file. The first release is one tag, such
as `git tag 2026.11.27-001 && git push origin 2026.11.27-001`. Before
it, a development build counts from `0000.00.00-000`.

On a tag, `release.yaml` waits for the `ci.yaml` run
of the same commit to pass, then runs `docker buildx bake --push`, which
builds and pushes `ghcr.io/chrisguidry/knock` under the version and
under `:latest`, with provenance and an SBOM, and pushes `deploy/` as
`ghcr.io/chrisguidry/knock-deploy` at the same version.
`docker-bake.hcl` holds the platforms, the tags, and the OCI labels and
annotations of the image, so `docker buildx bake --load` on a
workstation builds the same image. A change to a label or an annotation
goes in that file, not in the Dockerfile.

A push to `main` is a development build, versioned from the most recent
release tag plus a suffix: `2026.11.27-001-dev-003-abcdef01` is three
commits past `2026.11.27-001`, at commit `abcdef01`. A development build
never moves `:latest`.
