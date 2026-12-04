# Design

knock checks from outside that each web site of a
[Kubernetes](https://kubernetes.io/) cluster answers, and that the
sign-in gate in front of a site is still closed. It sends the HTTP
requests that its resources declare, on an interval, and exports each
result to [Prometheus](https://prometheus.io/). Alert rules on those
results page through
[Alertmanager](https://prometheus.io/docs/alerting/latest/alertmanager/).

## Why

A site behind a sign-in gate can fail in two ways. It can stop
answering, which its users notice soon. Or a change to an `Ingress`, a
proxy, or the application can remove the gate, and the site shows what
the gate guarded to anyone. Nothing inside the cluster sees the second
failure, because the application is healthy. knock requests each site
the way a visitor would, through each way in, and pages when the answer
is wrong.

knock is for people who serve sites through a cluster's `Ingress`
objects and already run Prometheus and Alertmanager. It has no database,
no dashboard, and no notifier of its own.

## Principles

- **A check is what a visitor gets.** Each run opens a new connection
  and makes a full TLS handshake. A result never comes from a
  connection or a session that an earlier run left open.
- **An open gate pages at once.** A site that does not answer, or
  answers wrong, pages only after two failed runs in a row. One failed
  run that the next run recovers from pages nothing. A site that
  answers without its gate exposes what the gate guarded, so its alert
  does not wait for a second run.
- **Each kind of failure has its own alert.** No answer, a wrong
  answer, an open gate, and a request that knock could not send each
  fire a different alert, because each needs a different person to act.
- **An alert is about a request, not a pod.** The alert rules drop the
  pod from each series. A failover from one replica to another neither
  resolves a page nor restarts its wait.
- **A Knock runs all of what it declares or none of it.** The first
  problem in a Knock refuses the whole Knock. A Knock that was accepted
  keeps running its last accepted requests for 15 minutes after a
  refusal, so a change made in two steps does not resolve a page.
- **knock sends a `Secret` only with its owner's consent.** RBAC cannot
  limit a get to some `Secret` objects. The owner consents by putting a
  label on the `Secret`, and a header that names any other `Secret`
  fails.
- **Every `Ingress` host is covered or excused.** A host that no Knock
  checks fires an alert, until someone adds a Knock or writes on the
  `Ingress` why it needs none.
- **The pod keeps no state.** A replica reads everything from the API
  server when it starts to lead. Each Knock's status records when each
  failing request last passed, so a new leader measures an outage from
  the same time.

## Architecture

**The resources.** An `Entrance` is a way in to the sites: the internet,
the ingress controller's address on the local network, or a public
proxy. A `KnockClass` contains requests that many sites share. A `Knock`
names one site's `Ingress`, the classes to run on its hosts and paths,
and requests of its own. `Entrance` and `KnockClass` are cluster-scoped,
and a `Knock` lives beside the `Ingress` it checks.

**The expansion.** Each `Knock` expands to a list of requests: each of
its requests on each host of its `Ingress`, through each `Entrance` that
carries the request's scheme, `http` or `https`. The expansion depends
only on the resources, so a change to any of them expands the `Knock`
again on the next reconcile pass.

**The controller.** The leader's reconcile loop keeps the schedule, the
series, and each `Knock`'s status in step with what the Knocks expand
to.

**The prober and its schedule.** The schedule runs each expanded request
on its `Knock`'s interval, a bounded number at a time. The prober sends
one request and judges the answer.

**The metrics and the alert rules.** knock exports one set of series
for each expanded request. The alert rules ship beside knock for the
[Prometheus Operator](https://prometheus-operator.dev/), and they decide
what pages.

**The election.** Two replicas run. The one that holds a `Lease` sends
the requests and exports the results, and the other waits. When the
leader's node fails, the other replica takes the `Lease` once it
expires, so checks stop for at most that long.
