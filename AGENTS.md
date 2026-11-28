# Working on knock

This repository holds the `Entrance`, `KnockClass`, and `Knock` resources
and knock, the program that runs the requests they declare and exports
the results to Prometheus. Alertmanager pages on the rules in
`deploy/monitoring/`; knock has no other backend.

`make test` runs every check CI runs, except the e2e job, which is
`make e2e`.

## Layout

knock is one flat `package main`, with files grouped by prefix:

- `kube_*.go`: the Kubernetes API client, written against the HTTP API
  with no client-go. These files started as copies of
  healthchecks-operator's, and `kube_store.go` is kept the same as
  healthchecks-operator's and redis-operator's, apart from
  `rejections`.
- `api_*.go`: the Go types that mirror the CRDs in `deploy/*-crd.yaml`.
  The YAML is written by hand, and `api_crd_test.go` checks it.
- `expand.go`: a Knock's requests crossed with its hosts, its paths, and
  the Entrances, with each template run.
- `reconcile*.go`, `status.go`: the reconcile loop, which keeps the probe
  schedule, the series, and each Knock's status in step with what the
  Knocks expand to.
- `probe*.go`: the HTTP prober and the schedule that runs the probers.
- `metrics.go`: every series, the ones the alerts read included.
- `leader.go`: leader election through a Lease.

## Tests

Tests run against fakes of the real servers: `kube_server_test.go` for the
Kubernetes API, and `httptest` servers for the sites a request reaches.
Use them. Do not add mocks.

The alert rules in `deploy/monitoring/prometheusrule.yaml` have promtool
tests in `deploy/monitoring/rules_test.yaml`. `api_rules_test.go` runs
them on the promtool that `make test` downloads and pins, and skips them
under a bare `go test`. A change to a rule's `expr` or annotations
changes its tests in the same commit.

## Privacy

This repository is public. Use example.com, example.net, and the
documentation address ranges in examples and tests, and keep the names of
real hosts and services out of it.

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
