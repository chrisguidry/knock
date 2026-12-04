# Design

knock checks, from outside, that each web site of a
[Kubernetes](https://kubernetes.io/) cluster answers, and that the
sign-in gate in front of a site is still closed. It sends the HTTP
requests that its resources declare, on an interval, and exports each
result to [Prometheus](https://prometheus.io/). Alert rules on those
results page through
[Alertmanager](https://prometheus.io/docs/alerting/latest/alertmanager/).

## Why

A site behind a sign-in gate can fail in two ways. It can stop
answering, which its users notice soon. Or it can answer without its
gate, after a change to an `Ingress`, a proxy, or the application, and
show what the gate guarded to anyone. Nothing that runs inside the
cluster sees the second failure, because the application is healthy.
knock asks each site what a visitor would get, through each way in that
a visitor can take, and pages when the answer is wrong.

It is for whoever runs sites from a cluster's `Ingress` objects and
already runs Prometheus and Alertmanager. knock has no other backend:
no database, no dashboard, and no notifier of its own.

## Principles

- **A check is what a visitor gets.** Each run opens a new connection
  and makes a full TLS handshake, so a result never comes from a
  connection or a session that an earlier run left open.
- **A gate that answers open pages at once.** A site that does not
  answer, or answers wrong, pages only after two failed runs in a row,
  so one failed run that the next run recovers from pages nothing. A
  site that answers without its gate shows what the gate guarded, so
  it does not wait for a second run.
- **A failure is sorted by what the request got.** No answer, an answer
  that failed its expectations, an open gate, and a request that knock
  could not send each page as a different alert, because each one needs
  a different person to act.
- **An alert is about a request, not a pod.** The alert rules drop the
  pod from each series, so a failover from one replica to another
  neither resolves a page nor restarts its wait.
- **A Knock runs all of what it declares or none of it.** The first
  problem in a Knock refuses the whole Knock, and a Knock that was
  accepted keeps its last accepted requests for a while after a refusal,
  so a change made in two steps does not resolve a page.
- **knock sends a `Secret` only with its owner's consent.** RBAC cannot
  limit a get to some `Secret` objects, so a label on the `Secret` is
  the consent, and a header that names any other `Secret` fails.
- **Every `Ingress` host is covered or excused.** A host that no Knock
  checks is itself an alert, until someone adds a Knock or writes on the
  `Ingress` why it needs none.
- **The pod keeps no state.** Each replica reads everything from the
  API server when it starts to lead. What a new leader needs to keep an
  outage's age is in each Knock's status.

## Architecture

**The resources.** An `Entrance` is a way in to the sites: the internet,
the ingress controller's address on the local network, or a public
proxy. A `KnockClass` holds requests that many sites share. A `Knock`
names one site's `Ingress`, the classes to run on its hosts and paths,
and requests of its own. The two shared kinds are cluster-scoped, and a
`Knock` lives beside the `Ingress` it checks.

**The expansion.** Each `Knock` expands to a list of requests: each of
its requests on each host of its `Ingress`, through each `Entrance` that
carries the request's scheme. The expansion is a pure function of the
resources, so a change to any of them expands the `Knock` again on the
next pass.

**The controller.** The leader's reconcile loop keeps the schedule, the
series, and each `Knock`'s status in step with what the Knocks expand
to.

**The prober and its schedule.** The schedule runs each expanded request
on its `Knock`'s interval, a bounded number at a time, and the prober
sends one request and judges the answer.

**The metrics and the alert rules.** knock exports one set of series
for each expanded request. The alert rules, which ship beside knock for
the [Prometheus Operator](https://prometheus-operator.dev/), decide what
pages. knock itself decides nothing about paging.

**The election.** Two replicas run, and the one that holds a `Lease`
sends the requests and exports the results. The other waits, so one
node that fails stops no check for longer than the `Lease` takes to
pass.
