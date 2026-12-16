---
name: troubleshoot
description: Find why a Knock is not accepted or not passing, or why a knock alert fired, from the Knock's Accepted and Passing conditions, status.requests, the alert's labels, the Lease, and knock's log. Use when a Knock shows Accepted False or Passing False, when KnockAnsweredOpen, KnockDown, KnockMismatch, KnockConfigError, KnockStale, KnockNotAccepted, KnockUncoveredHost, KnockAbsent, or KnockStuck fires, when no knock alert fires at all, or when a knock pod is Pending.
---

# Troubleshoot knock

knock runs as the `Deployment` `knock`, in the namespace that its
kustomization sets, `knock` unless you changed it. Start with the
Knocks:

```sh
kubectl get knocks -A -o wide
```

Each `Knock` has the conditions `Accepted` and `Passing`.
`kubectl describe knock` shows each message. [`metrics.md`](metrics.md) lists every series and its labels.

## Accepted

`Accepted` is `True` when the `Knock` expanded to requests. It is
`False` with one of these reasons:

| Reason | Cause |
| --- | --- |
| `ClassNotFound` | A class the `Knock` names does not exist. |
| `EntranceNotFound` | A request names an `Entrance` that does not exist. |
| `IngressNotFound` | The `Ingress` `ingressRef` names does not exist. |
| `DuplicateRequestName` | Two requests have one name on one host and `Entrance`. |
| `NoRequests` | The `Knock` expands to nothing: no hosts, no requests, or no `Entrance` that carries their schemes. |
| `InvalidSpec` | The `Knock` does not decode, such as a class that is neither a name nor an object; an interval under the minimum; a template that fails; or a URL that is not http or https once its template runs. |
A `Knock` that was accepted and is then refused keeps running the
requests it last accepted for 15 minutes, with `Accepted` `False`. A
change made in two steps, such as a class renamed before its Knocks,
does not delete the requests' series or resolve their pages. After the
15 minutes the `Knock` runs none.

## Passing

`Passing` is `True` when every request passed on its last run. It is
`False` with `RequestsFailed` and one line for each request that
failed. It is `Unknown` with `NotRunYet` before every request has run,
or with `NotAccepted`.

`status.requests` lists every request the `Knock` runs, with its host,
`Entrance`, and URL. While a request fails, its `lastSuccess` says when
it last passed, or when knock began running it. A new leader measures
the request's outage from that time.

## The alerts

Each alert is about a request, not a pod. The `PrometheusRule` records
each series without its pod labels, so a failover from one replica to
the other neither resolves an alert nor restarts its wait.

Each alert's `summary` is the same for every alert of its rule, so it
can title a group of them. The `subject` annotation names what one
alert is about: the host for a request's alerts and `KnockUncoveredHost`,
the `Knock` for `KnockNotAccepted`, and the leader's pod for
`KnockStuck`. The `description` names the rest, such as the request,
the `Entrance`, and the `Knock`. `KnockDown` fires once for each
request and `Entrance`, so an outage of one host through two
`Entrance`s is two alerts with the same subject.

| Alert | Fires when | Look at |
| --- | --- | --- |
| `KnockAnsweredOpen` | A gate request failed with a 2xx or 3xx: the site answered, and the gate may be gone. | The site itself, now. `Passing` says what was wrong. |
| `KnockDown` | A request failed with no answer or a 5xx, for two runs in a row. | The site, and the `Entrance` the alert names. `Passing` has the error. |
| `KnockMismatch` | A request failed with any other answer, such as a wrong redirect, for two runs in a row. | `Passing` says what was wrong. |
| `KnockConfigError` | knock cannot send a request, such as for a `Secret` it may not read. | `Passing` names the request, and "A config error" below. |
| `KnockStale` | A request has not run in twice its `Knock`'s interval. | knock's log. |
| `KnockNotAccepted` | A `Knock` is not accepted. | `Accepted`, above. |
| `KnockUncoveredHost` | An `Ingress` host has no `Knock` and no exemption. | The `check-a-site` skill, "Cover every Ingress host". |
| `KnockAbsent` | No replica of knock leads, so nothing runs and no other alert can fire. | The `Deployment`, its pods' logs, and the `Lease`. |
| `KnockStuck` | The leader has finished no pass in five minutes. | The leader's log. |
`KnockDown` and `KnockMismatch` fire once the last success is more than
two of the `Knock`'s intervals and a minute old. At any interval, that
takes two failed runs in a row, so one failed run that the next run
recovers from pages nothing. At the default `5m` interval, an outage
pages about eight minutes after its first failed run.
`KnockAnsweredOpen` does not wait for a second run.

A site that sends its status and headers and then stalls past a
request's 10-second limit counts as no answer, and fires `KnockDown`.

### A config error

These are config errors:

- a header that names a `Secret` without the label
  `knock.guid.foo/readable: "true"`;
- a missing `Secret` or key;
- an `Entrance` address that is not a host.

Such a run has no status code, so it fires `KnockConfigError` and never
`KnockDown`. Label the `Secret` as the `check-a-site` skill shows.

## No alert fires at all

knock exports its results whether or not
[Prometheus](https://prometheus.io/) loads its rules.
When a `Knock` has run, query Prometheus:

- `count(knock:request_success)` returns nothing: your Prometheus does
  not select the `PrometheusRule`. The `install` skill, "Add the
  monitoring", shows the patch.
- `knock_request_success` is missing too, while `knock_leader` is 1 on
  a pod: Prometheus does not select the `PodMonitor`.

## The replicas

Two replicas run. The one that holds the `Lease` `knock` in its
namespace sends the requests. When it stops, the standby takes the
`Lease` and lists every resource it watches, and every request is due
at once. The old
leader deletes its result series as it stops leading. Only the leader
exports results, so a standby's scrape has none.

```sh
kubectl -n knock get lease knock -o jsonpath='{.spec.holderIdentity}{"\n"}'
kubectl -n knock logs deploy/knock
```

The holder is the leader's pod name, then `_` and a random suffix.
`kubectl logs deploy/knock` reads one pod, which may be the standby, so
read the pod that the `Lease` names.

A replica that stays `Pending` on a cluster of one node is expected,
because the base requires the two replicas on different nodes. The
running replica leads and does the work.
