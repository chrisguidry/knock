# knock

knock sends HTTP requests to each web site in your
[Kubernetes](https://kubernetes.io/) cluster, the way a visitor from
outside would. It alerts you when a site stops answering, or when a
site that should show a sign-in page shows something else.

```yaml
apiVersion: knock.guid.foo/v1
kind: Knock
metadata: { name: dashboard, namespace: example }
spec:
  ingressRef: dashboard
  requests:
    - name: /admin shows the sign-in page
      url: https://{{.Host}}/admin
      followRedirects: true
      gate: true
      response: { bodyContains: '<form action="/sign-in"' }
```

A sign-in page can vanish after a change to an `Ingress` or a proxy,
while the application behind it stays healthy. knock sends the request
above to every host of the `Ingress`.

Results go to [Prometheus](https://prometheus.io/), and knock's alert
rules fire through
[Alertmanager](https://prometheus.io/docs/alerting/latest/alertmanager/):

- A `gate: true` request that gets another page: within minutes.
- A site that fails to answer, or answers wrong, twice in a row.
- An `Ingress` host that no `Knock` checks: a warning.

## Install

knock needs:

- A Kubernetes cluster and `kubectl`. knock runs two replicas on
  separate nodes. On a single node, the second stays `Pending`, and
  knock still works.
- The [Prometheus Operator](https://prometheus-operator.dev/), with
  Alertmanager, for the alerts.

Write a [kustomization](https://kustomize.io/) with knock's base and its
monitoring component. Replace `<version>` with a release, such as
`2026.12.03-001`. The releases are this repository's
[tags](https://github.com/chrisguidry/knock/tags).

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

Check that your Prometheus loads knock's alert rules. If it does not,
no alert fires, and knock still looks healthy. A Prometheus that selects
rules by label needs that label on the `PrometheusRule`. The
[`install`](skills/install/SKILL.md) skill shows the patch and the query
that checks it. It also covers [Flux](https://fluxcd.io/), the
environment variables, and upgrades.

## First use

You declare the checks with three kinds:

- `Entrance`: a path the requests take to your sites, such as straight
  over the internet, to the ingress controller's LAN address, or through
  a public proxy.
- `KnockClass`: requests that many sites share, such as "this path shows
  the sign-in page".
- `Knock`: the checks for one site. It names the site's `Ingress`, the
  classes to run on its hosts, and requests of its own.

knock runs each request on every host of the `Ingress`, once through
each `Entrance` that carries the request's scheme.

The first check asks whether `https://example.com/` answers `200`. It
declares an `Entrance` named `direct`, whose empty spec sends each
request the way any visitor's would go, and a `Knock` with one request:

```yaml
# first.yaml
apiVersion: knock.guid.foo/v1
kind: Entrance
metadata:
  name: direct
spec: {}
---
apiVersion: knock.guid.foo/v1
kind: Knock
metadata:
  name: example
  namespace: default
spec:
  requests:
    - name: the home page answers
      url: https://example.com/
      response:
        status: [200]
```

```sh
kubectl apply -f first.yaml
kubectl get knock example
```

Within a minute, `ACCEPTED` and `PASSING` both show `True`.

For your own site, add `ingressRef: <its Ingress>` under `spec`, and
write each URL with `{{.Host}}`. A request with `gate: true` checks that
a page shows your sign-in page, and alerts within minutes when it shows
anything else:

```yaml
    - name: the dashboard is behind the sign-in page
      url: https://{{.Host}}/dashboard
      followRedirects: true
      gate: true
      response:
        bodyContains: '<form action="/sign-in"'
```

[`deploy/examples/`](deploy/examples/) shares that check among sites
with a `KnockClass`, and checks the redirect from http to https.

## Skills

[`skills/`](skills/) contains a guide for each task, as
[Agent Skills](https://agentskills.io/):

- [`install`](skills/install/SKILL.md): install knock, add its alerts to
  Prometheus, pin and upgrade a release, and remove it.
- [`check-a-site`](skills/check-a-site/SKILL.md): declare the
  `Entrance`, `KnockClass`, and `Knock` objects that check a site and
  its sign-in gate, and send a header from a `Secret`.
- [`troubleshoot`](skills/troubleshoot/SKILL.md): find why a `Knock` is
  not accepted or not passing, or why an alert fired.

The repository is its own plugin marketplace. In
[Claude Code](https://claude.com/product/claude-code):

```sh
claude plugin marketplace add chrisguidry/knock
claude plugin install knock@knock
```

In [Codex](https://github.com/openai/codex):

```sh
codex plugin marketplace add chrisguidry/knock
codex plugin add knock@knock
```

Any other agent that supports Agent Skills can use `skills/` directly.

## More

The design is in [`plans/00-design.md`](plans/00-design.md).

MIT. See [LICENSE](LICENSE).

Report a problem at <https://github.com/chrisguidry/knock/issues>.
