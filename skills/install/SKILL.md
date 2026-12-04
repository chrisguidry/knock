---
name: install
description: Install knock on a Kubernetes cluster from its kustomize base, through a git URL or the knock-deploy OCI artifact with Flux, pin a release, add the PodMonitor and the PrometheusRule, check that Prometheus loads the rules, tune its environment, upgrade it, and remove it. Use when installing knock, writing a knock overlay, pinning or upgrading knock to a new release, adding its alerts to Prometheus, or uninstalling it.
---

# Install knock

knock is one `Deployment`, `knock`, of two replicas. This skill installs
it from the kustomize base in `deploy/`, adds its monitoring, checks
that it runs, and covers upgrades and removal. The design is in
`../../plans/00-design.md`.

## Requirements

- A [Kubernetes](https://kubernetes.io/) cluster, and `kubectl` with a
  context that can create CRDs, a `ClusterRole`, and a
  `ClusterRoleBinding`.
- Two nodes or more. The base requires the two replicas on different
  nodes, so one node failure cannot stop both. On a cluster of one node,
  one replica runs and the other stays `Pending`, and knock still
  works.
- For the alerts: the [Prometheus
  Operator](https://prometheus-operator.dev/), a Prometheus that it
  runs, and [Alertmanager](https://prometheus.io/docs/alerting/latest/alertmanager/).
  knock exports its results to Prometheus and has no other backend.
- Optional: [Flux](https://fluxcd.io/), to follow releases from the
  OCI artifact.

The image `ghcr.io/chrisguidry/knock` is public and needs no login.

## What the base creates

`deploy/` is a [kustomize](https://kustomize.io/) base. It installs:

- The CRDs of the three kinds in the group `knock.guid.foo`:
  `entrances` and `knockclasses`, which are cluster-scoped, and
  `knocks`, which are namespaced.
- The RBAC: the `ServiceAccount` `knock`, a `ClusterRole` and
  `ClusterRoleBinding` that read the three kinds, every `Ingress`, and
  `Secret` objects by name, and a `Role` and `RoleBinding` for the
  `Lease` in knock's own namespace. knock's `ServiceAccount` can read every
  `Secret` in the cluster, because RBAC cannot limit a get to some
  `Secret` objects. knock sends only a `Secret` labelled
  `knock.guid.foo/readable: "true"`; the `check-a-site` skill says how.
- The `Deployment` `knock`, of two replicas, in the namespace `knock`,
  with a required pod anti-affinity on `kubernetes.io/hostname`. A
  rollout stops a replica before it starts its replacement, so a
  cluster with no spare node does not stall it.
- The `PodDisruptionBudget` `knock`, which lets a drain stop one replica
  at a time.

The base sets the image to `ghcr.io/chrisguidry/knock:latest`. It does
not create the namespace, so that a kustomization that removes knock
never deletes a namespace that other workloads share. Create it
yourself, or set the kustomization's `namespace` to one you already
run. The `ServiceAccount` and the `ClusterRoleBinding`'s subject follow
it.

The base declares no `Entrance` and no `KnockClass`, because each
cluster's ways in and its sign-in pages are its own.
`deploy/examples/` shows some.

## Install from git

Take the base through your own GitOps and pin a release. A release is a
tag of this repository, such as `2026.12.03-001`; the tags are at
<https://github.com/chrisguidry/knock/tags>. Use the same version for
the base and the image:

```yaml
# knock/kustomization.yaml
resources:
  - https://github.com/chrisguidry/knock//deploy?ref=<version>
components:
  - https://github.com/chrisguidry/knock//deploy/monitoring?ref=<version>
images:
  - name: ghcr.io/chrisguidry/knock
    newTag: <version>
```

```sh
kubectl create namespace knock
kubectl apply -k knock/
kubectl -n knock rollout status deploy/knock
```

Leave out `components` on a cluster without the Prometheus Operator.

## Install with Flux

With Flux, follow the OCI artifact `oci://ghcr.io/chrisguidry/knock-deploy`
instead. Each version publishes `deploy/` there with the image already
set to the same version, so the manifests and the image move in one
revision. The tag `latest` of the artifact moves on each release, the
same as the image's.

A push to `main` is a development build, versioned from the most recent
release: `2026.12.03-001-dev-003-abcdef01` is three commits past
`2026.12.03-001`, at commit `abcdef01`. A development build never moves
`latest`. To pin one from git, use the full commit in `ref`; the
release workflow's run summary prints the lines to paste.

## Add the monitoring

The `deploy/monitoring` component adds a `PodMonitor` and the
`PrometheusRule`, for a cluster that runs the Prometheus Operator. It
changes nothing in the base. A component's resources do not take the
base's namespace, so the `PodMonitor` and the `PrometheusRule` name
`knock` themselves. A kustomization that takes the component and sets a
namespace moves them with knock.

The `PodMonitor` sets `honorLabels: true`. knock's series carry the
namespace of the `Knock` or the `Ingress` they report on, and without it
every alert would name knock's own namespace.

Check that your Prometheus selects both. Its `podMonitorSelector` and
`ruleSelector` pick objects by label, and the component sets none beyond
`app.kubernetes.io/name: knock`. A Prometheus that skips the
`PrometheusRule` still scrapes every result, so knock looks healthy
while no alert can fire. Patch on the labels your Prometheus selects:

```yaml
patches:
  - target:
      kind: PrometheusRule
    patch: |
      apiVersion: monitoring.coreos.com/v1
      kind: PrometheusRule
      metadata:
        name: knock
        labels:
          enabled: "true"
```

Then confirm that Prometheus has the rules: `count(knock:request_success)`
returns a value once they load and a `Knock` has run.

## Check that it runs

```sh
kubectl -n knock get pods -l app=knock
kubectl -n knock get lease knock
```

Both pods are `Ready`. A replica is ready unless it leads and has not
yet listed what it watches. The `Lease` `knock` names the leader, which
is the replica that sends the requests. Only the leader exports
results, so a scrape of the standby has none.

Each pod serves `/metrics` and `/healthz` on the port `metrics`, 9200.

## The environment

The environment of the container takes:

| Variable | Default | Meaning |
| --- | --- | --- |
| `OPERATOR_NAMESPACE` | none; the base sets the pod's namespace | Where the replicas' `Lease` lives. The base sets it from the downward API, and knock does not start without it. |
| `METRICS_PORT` | `9200` | The port of `/metrics` and `/healthz`. |
| `PROBE_CONCURRENCY` | `16` | How many requests run at once. |

To run more or fewer requests at once, patch in `PROBE_CONCURRENCY`:

```yaml
patches:
  - target:
      kind: Deployment
      name: knock
    patch: |
      - op: add
        path: /spec/template/spec/containers/0/env/-
        value:
          name: PROBE_CONCURRENCY
          value: "32"
```

## Upgrade

Set the new version in both `ref`s and in `newTag`, and apply again.
With Flux, move the `OCIRepository`'s tag, or follow `latest`. The pods
keep no state, so a new leader reads everything from the API server and
runs every request at once.

## Remove

```sh
kubectl delete -k knock/
```

This deletes the CRDs, and with them every `Entrance`, `KnockClass`, and
`Knock`. It leaves the namespace, which you created.
