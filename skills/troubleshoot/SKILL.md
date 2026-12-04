---
name: troubleshoot
description: Find why a Knock is not accepted or not passing, or why a knock alert fired, from the Knock's Accepted and Passing conditions, status.requests, the alert's labels, the Lease, and knock's log. Use when a Knock shows Accepted False or Passing False, when KnockAnsweredOpen, KnockDown, KnockMismatch, KnockConfigError, KnockStale, KnockNotAccepted, KnockUncoveredHost, KnockAbsent, or KnockStuck fires, when no knock alert fires at all, or when a knock pod is Pending.
---

# Troubleshoot knock

knock runs as the `Deployment` `knock`, in the namespace that its
kustomization set, `knock` unless changed. Start with the Knocks:

```sh
kubectl get knocks -A -o wide
```

Each `Knock` has two conditions, `Accepted` and `Passing`. The wide
output adds the reason of each. `kubectl describe knock` shows each
condition's message. `metrics.md` beside this file lists every series
and its labels.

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
requests it last accepted for 15 minutes, with `Accepted` `False`, so a
moment in a change, such as a class renamed before its Knocks, neither
deletes the requests' series nor resolves their pages. After that it
runs none.

## Passing

`Passing` is `True` when every request passed on its last run, `False`
with `RequestsFailed` and one line for each request that failed, and
`Unknown` with `NotRunYet` before every request has run, or
`NotAccepted`.

`status.requests` lists every request the `Knock` runs, with its host,
`Entrance`, and URL, and, while the request fails, `lastSuccess`: when
it last passed, or when knock began running it. A new leader starts the
request's outage from it.

## The alerts

The `PrometheusRule` first records each series without its pod,
instance, container, and endpoint, so an alert is about a request, and a
failover from one replica to the other neither resolves it nor restarts
its wait. It sorts each failure by what the request got:

| Alert | Fires when | Look at |
| --- | --- | --- |
| `KnockAnsweredOpen` | A gate request failed with a 2xx or 3xx: the site answered, and the gate may be gone. | The site itself, now. `Passing` says what was wrong. |
| `KnockDown` | A request failed with no answer or a 5xx, and its last success is more than two intervals and a margin old. | The site, and the `Entrance` the alert names. `Passing` has the error. |
| `KnockMismatch` | A request failed with any other answer, such as a wrong redirect, and its last success is as old. | `Passing`, which says what was wrong. |
| `KnockConfigError` | knock cannot send a request, such as for a `Secret` it may not read. | `Passing`, which says which. |
| `KnockStale` | A request has not run in twice its `Knock`'s interval. | knock's log. |
| `KnockNotAccepted` | A `Knock` is not accepted. | `Accepted`, above. |
| `KnockUncoveredHost` | An `Ingress` host has no `Knock` and no exemption. | The `check-a-site` skill, "Cover every Ingress host". |
| `KnockAbsent` | No replica of knock leads, so nothing runs and no other alert can fire. | The `Deployment`, its pods' logs, and the `Lease`. |
| `KnockStuck` | The leader has finished no pass in five minutes. | The leader's log. |

`KnockDown` and `KnockMismatch` measure an outage from the last success,
and fire once it is more than two of the `Knock`'s intervals and a
minute old. That takes two failed runs in a row at any interval, so one
failed run that the next run recovers from pages nothing. At the default
interval, an outage pages about eight minutes after its first failed
run. `KnockAnsweredOpen` does not wait for a second run.

A site that sends its status and headers and then stalls past the
10-second limit of a request counts as no answer, and lands in
`KnockDown`.

### A config error

A header that names a `Secret` without the label
`knock.guid.foo/readable: "true"`, a `Secret` or a key that is missing,
and an `Entrance` address that is not a host are config errors. Such a
run has no status code, so it never reads as a site that did not answer.
Label the `Secret` as the `check-a-site` skill shows.

## No alert fires at all

knock exports its results whether or not Prometheus loads its rules. If
`count(knock:request_success)` returns nothing while a `Knock` has run,
your Prometheus does not select the `PrometheusRule`, and the `install`
skill, "Add the monitoring", shows the patch. If `knock_request_success`
itself is missing while a `Knock` has run and `knock_leader` is 1 on a
pod, Prometheus does not select the `PodMonitor`.

## The replicas

Two replicas run, and the one that holds the `Lease` `knock` in its
namespace sends the requests. When it stops, the standby takes the
`Lease`, lists everything, and every request is due at once. The old
leader deletes its result series as it stops leading. Only the leader
exports results, so a standby's scrape holds none.

```sh
kubectl -n knock get lease knock -o jsonpath='{.spec.holderIdentity}{"\n"}'
kubectl -n knock logs deploy/knock
```

The holder is the leader's pod name, then `_` and a random suffix.
`kubectl logs deploy/knock` reads one pod, which may be the standby, so
read the pod that the `Lease` names.

A replica that stays `Pending` on a cluster of one node is expected: the
base requires the two replicas on different nodes. knock runs on the
other one.
