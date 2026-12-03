# knock

knock checks, from outside, that each web host answers and that its
sign-in gate is still closed. It watches `Knock` resources, sends the HTTP
requests they declare on an interval, and exports each result to
Prometheus. The alert rules in `deploy/monitoring/` page through
Alertmanager. There is no other backend.

A site's requests come from three resources:

- An `Entrance` is a way in: the internet, the LAN address of the ingress
  controller, or a public proxy.
- A `KnockClass` holds requests that many sites share, such as "this path
  shows the sign-in page".
- A `Knock` names an Ingress, the classes to run on its hosts and on which
  paths, and requests of its own.

Every request runs on every host of the Knock's Ingress, through every
Entrance that carries the request's scheme.

## Install

`deploy/` is a kustomize base. It installs the three CRDs, the RBAC, and
one Deployment of two replicas into the namespace `knock`, and it names
the image `ghcr.io/chrisguidry/knock:latest`. It does not create the
namespace: create it yourself, or set the kustomization's `namespace` to
one you already run. Take the base through your own GitOps and pin a
release:

```yaml
resources:
  - https://github.com/chrisguidry/knock//deploy?ref=<version>
components:
  - https://github.com/chrisguidry/knock//deploy/monitoring?ref=<version>
images:
  - name: ghcr.io/chrisguidry/knock
    newTag: <version>
```

With Flux, follow the OCI artifact `oci://ghcr.io/chrisguidry/knock-deploy`
instead. Each version publishes `deploy/` there with the image already set
to the same version, so the manifests and the image move in one revision.

The `deploy/monitoring` component adds a PodMonitor and the
PrometheusRule, for a cluster that runs the Prometheus Operator.

Check that your Prometheus selects both. Its `podMonitorSelector` and
`ruleSelector` pick objects by label, and the component sets none beyond
`app.kubernetes.io/name: knock`. A Prometheus that skips the
PrometheusRule still scrapes every result, so knock looks healthy while
no alert can fire. Patch on the labels your Prometheus selects:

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
returns a value once they load.

The environment of the container takes:

| Variable | Default | Meaning |
| --- | --- | --- |
| `OPERATOR_NAMESPACE` | the pod's namespace | Where the replicas' Lease lives. |
| `METRICS_PORT` | `9200` | The port of `/metrics` and `/healthz`. |
| `PROBE_CONCURRENCY` | `16` | How many requests run at once. |

## Entrances

```yaml
apiVersion: knock.guid.foo/v1
kind: Entrance
metadata:
  name: direct
spec: {}
---
apiVersion: knock.guid.foo/v1
kind: Entrance
metadata:
  name: lan
spec:
  address: ingress.example.net
  tlsVerify: false
  schemes: [https]
```

An Entrance with an empty spec resolves each request's host as any
visitor would. One with an `address` dials that host, or host:port, in
place of the request's host. The URL does not change, so the Host header
and the TLS server name stay the request's host, and the request reaches
the same site by another path. An address with no port takes the URL's
port. A followed redirect to the same host, on any port, dials the
address too. A redirect to another host, such as a sign-in page on its
own domain, resolves that host as any visitor would.

`tlsVerify: false` accepts any certificate from the request's own host,
for an address whose certificate does not name the hosts behind it. A
redirect to another host verifies that host's certificate. `schemes` lists what the
Entrance carries, `http`, `https`, or both when empty.

## KnockClasses

```yaml
apiVersion: knock.guid.foo/v1
kind: KnockClass
metadata:
  name: sign-in-gate
spec:
  requests:
    - name: "{{.Path}} is behind the sign-in gate"
      url: https://{{.Host}}{{.Path}}
      followRedirects: true
      gate: true
      response:
        status: [200]
        bodyContains: '<form action="/sign-in"'
```

A request's `name`, `url`, header values, and the response's `headers`
and `bodyContains` are Go templates. They read two fields: `.Host`, a host
of the Knock's Ingress, and `.Path`, a path the Knock gives the class. A
template that reads any other field refuses the Knock.

A request's fields:

- `name` is required. It names the request in the series and in the
  `Passing` condition, so it must be unique on each host and Entrance once
  its template runs. A class that runs on several paths puts `{{.Path}}`
  in its name.
- `url` is the http or https URL to GET.
- `headers` are sent with the request, each with a `value` or a
  `valueFrom.secretKeyRef` in the Knock's namespace. A header named `Host`
  sets the Host header.
- `followRedirects: true` follows redirects and judges the last response.
  Without it, the request judges the first response, so it can expect a
  301 and its `Location`.
- `entrances` limits the request to the Entrances it names. Without it,
  the request goes through every Entrance that carries its scheme.
- `gate: true` marks a request that proves a sign-in gate stands in front
  of the site. When it fails with a 2xx or 3xx answer, the site answered
  and its gate may be gone, and `KnockAnsweredOpen` pages within minutes.
- `response.status` is the set of statuses that pass, any 2xx or 3xx
  when empty. `response.headers` are the headers the response must have
  with exactly those values, and `response.bodyContains` text the first
  MiB of the body must hold.
- `response.keyExchange` is the set of TLS key exchange groups that pass,
  named as Go's `tls.CurveID` names them, such as `X25519MLKEM768`. The
  handshake must have negotiated one of them, so a server that falls back
  to a classical group, or to TLS 1.2, fails the request. knock reads the
  connection that carried the response, so with `followRedirects` it
  checks the last hop. A request to an `http://` URL fails, because it has
  no handshake to check.

### Secrets

knock sends a Secret's value only when the Secret is labelled
`knock.guid.foo/readable: "true"`, and a header that names any other
Secret fails its request as a config error. RBAC cannot limit a get to
some Secrets, so knock's ServiceAccount can read every Secret in the
cluster, and anyone who may create a Knock could otherwise have knock
send a Secret of the Knock's namespace to a host of their choosing. The
label is the Secret owner's consent. A Knock reads Secrets only in its
own namespace.

## Knocks

```yaml
apiVersion: knock.guid.foo/v1
kind: Knock
metadata:
  name: site
  namespace: example
spec:
  ingressRef: site
  interval: 5m
  classes:
    - https-redirect
    - name: sign-in-gate
      paths: [/, /api/reports]
  skipEntrances:
    proxy: "LAN-only: the proxy does not route this site"
  requests:
    - name: the health endpoint answers
      url: https://{{.Host}}/healthz
      response:
        status: [200]
```

- `ingressRef` names an Ingress in the Knock's namespace, and its rules'
  hosts are the hosts the requests run on. A wildcard host such as
  `*.example.com` names no host to send to, so it is left out. A Knock with no Ingress runs
  each request once, and the URL names its host.
- `interval` is how often each request runs: `5m` unless set, and at
  least `1m`.
- `classes` names each class, alone or with the `paths` to run it on. A
  class with no paths runs on `/`.
- `skipEntrances` names Entrances this Knock does not go through, each
  with the reason. A skip of an Entrance that does not exist skips
  nothing, and the Accepted message notes it.
- `requests` are the Knock's own, with the same fields as a class's. Their
  `.Path` is `/`.

A change to the Ingress, a class, or an Entrance expands the Knock again
on the next pass.

### Status

`Accepted` is True when the Knock expanded to requests. It is False with
one of these reasons:

| Reason | Cause |
| --- | --- |
| `ClassNotFound` | A class the Knock names does not exist. |
| `EntranceNotFound` | A request names an Entrance that does not exist. |
| `IngressNotFound` | The Ingress `ingressRef` names does not exist. |
| `DuplicateRequestName` | Two requests have one name on one host and Entrance. |
| `NoRequests` | The Knock expands to nothing: no hosts, no requests, or no Entrance that carries their schemes. |
| `InvalidSpec` | The Knock does not decode, such as a class that is neither a name nor an object; an interval under the minimum; a template that fails; or a URL that is not http or https once its template runs. |

A Knock that was accepted and is then refused keeps running the requests
it last accepted for 15 minutes, with Accepted False, so a moment in a
change, such as a class renamed before its Knocks, neither deletes the
requests' series nor resolves their pages. After that it runs none.

`status.requests` lists every request the Knock runs, with its host,
Entrance, and URL, and, while the request fails, `lastSuccess`: when it
last passed, or when knock began running it. A new leader starts the
request's outage from it.

`Passing` is True when every request passed on its last run, False with
`RequestsFailed` and one line for each request that failed, and Unknown
with `NotRunYet` before every request has run, or `NotAccepted`.

## Metrics and alerts

Each request has six series, labelled `namespace`, `knock`, `host`,
`request`, `entrance`, and `gate`:

- `knock_request_success`: 1 when the last run met every expectation.
- `knock_request_status_code`: the status of the response the last run
  read, or 0 when no response arrived.
- `knock_request_last_run_timestamp_seconds`: when the last run finished.
- `knock_request_last_success_timestamp_seconds`: when the last run that
  passed finished, or when this replica began running the request, if
  none has passed since.
- `knock_request_duration_seconds`: how long it took.
- `knock_request_config_error`: 1 when knock could not send the request
  because of its configuration, such as a Secret it may not read. Such a
  run has no status code, so it never reads as a site that did not
  answer.

Each Knock has `knock_accepted` and, while accepted,
`knock_interval_seconds`. `knock_uncovered_host{namespace, ingress, host}`
is 1 for each Ingress host that no Knock names or reaches. The annotation
`knock.guid.foo/exempt: <reason>` on an Ingress excuses its hosts.

A series goes when its request, its Knock, or its host does. Only the
leader exports results, so a standby's scrape holds none.

The PrometheusRule first records each series without its pod, instance,
container, and endpoint, so an alert is about a request, and a failover
from one replica to the other neither resolves it nor restarts its wait.
It sorts each failure by what the request got:

| Alert | Fires when |
| --- | --- |
| `KnockAnsweredOpen` | A gate request failed with a 2xx or 3xx: the site answered, and the gate may be gone. |
| `KnockDown` | A request failed with no answer or a 5xx, and its last success is more than two intervals and a margin old. |
| `KnockMismatch` | A request failed with any other answer, such as a wrong redirect, and its last success is as old. |
| `KnockConfigError` | knock cannot send a request, such as for a Secret it may not read. |
| `KnockStale` | A request has not run in twice its Knock's interval. |
| `KnockNotAccepted` | A Knock is not accepted. |
| `KnockUncoveredHost` | An Ingress host has no Knock and no exemption. |
| `KnockAbsent` | No replica of knock leads, so nothing runs and no other alert can fire. |
| `KnockStuck` | The leader has finished no pass in five minutes. |

`KnockDown` and `KnockMismatch` measure an outage from the last success,
and fire once it is more than two of the Knock's intervals and a minute
old. That takes two failed runs in a row at any interval, so one failed
run that the next run recovers from pages nothing. At the default
interval, an outage pages about eight minutes after its first failed
run. `KnockAnsweredOpen` does not wait for a second run.

## Replicas and failover

Two replicas run, and the one that holds the Lease `knock` in its
namespace sends the requests. When it stops, the standby takes the Lease,
lists everything, and every request is due at once. The old leader deletes
its result series as it stops leading.

## Development

`make test` runs gofmt, go vet, the race tests, the alert rules' tests in
`deploy/monitoring/rules_test.yaml` on a pinned promtool, and the coverage
gate.
`make e2e` stands up k3s in Docker and runs knock against it. See
AGENTS.md for the layout and the release process.

## License

MIT. See LICENSE.
