---
name: check-a-site
description: Declare the Entrances, KnockClasses, and Knocks that check a web site from outside, such as that it answers, that plain http redirects to https, that its sign-in gate is still closed, or that its TLS handshake uses a post-quantum key exchange, send a header from a Secret, and cover or exempt every Ingress host. Use when adding a site to knock, writing a Knock, a KnockClass, or an Entrance, checking a sign-in page, sending a token header, or clearing a KnockUncoveredHost alert.
---

# Check a site

A site's checks come from three resources in the group
`knock.guid.foo/v1`:

- An `Entrance` is a way in: the internet, the LAN address of the
  ingress controller, or a public proxy. It is cluster-scoped.
- A `KnockClass` holds requests that many sites share, such as "this
  path shows the sign-in page". It is cluster-scoped.
- A `Knock` names an `Ingress`, the classes to run on its hosts and on
  which paths, and requests of its own. It lives in the `Ingress`'s
  namespace.

Every request runs on every host of the `Knock`'s `Ingress`, through
every `Entrance` that carries the request's scheme. `requests.md`
beside this file lists each field of a request.
`deploy/examples/` in the repository has one file of each kind.

## 1. Declare the Entrances

Declare these once for the cluster:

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

An `Entrance` with an empty spec resolves each request's host as any
visitor would. One with an `address` dials that host, or host:port, in
place of the request's host. The URL does not change, so the `Host`
header and the TLS server name stay the request's host, and the request
reaches the same site by another path. An address with no port takes the
URL's port. A followed redirect to the same host, on any port, dials the
address too. A redirect to another host, such as a sign-in page on its
own domain, resolves that host as any visitor would.

`tlsVerify: false` accepts any certificate from the request's own host,
for an address whose certificate does not name the hosts behind it. A
redirect to another host verifies that host's certificate. `schemes`
lists what the `Entrance` carries, `http`, `https`, or both when empty.

## 2. Declare the classes that sites share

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
and `bodyContains` are Go templates. They read two fields: `.Host`, a
host of the `Knock`'s `Ingress`, and `.Path`, a path the `Knock` gives
the class. A template that reads any other field refuses the `Knock`.

A request's `name` names it in the series and in the `Passing`
condition, so it must be unique on each host and `Entrance` once its
template runs. A class that runs on several paths puts `{{.Path}}` in
its name.

`gate: true` marks a request that proves a sign-in gate stands in front
of the site. When it fails with a 2xx or 3xx answer, the site answered
and its gate may be gone, and `KnockAnsweredOpen` pages within minutes.
Any other answer that fails waits for a second failed run.

`deploy/examples/knockclasses.yaml` also has `https-redirect`, which
expects plain http to answer `301` or `308` with a `Location` on https.

## 3. Declare the site's Knock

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

- `ingressRef` names an `Ingress` in the `Knock`'s namespace, and its
  rules' hosts are the hosts the requests run on. A wildcard host such
  as `*.example.com` names no host to send to, so it is left out. A
  `Knock` with no `Ingress` runs each request once, and the URL names
  its host.
- `interval` is how often each request runs: `5m` unless set, and at
  least `1m`.
- `classes` names each class, alone or with the `paths` to run it on. A
  class with no paths runs on `/`.
- `skipEntrances` names `Entrance` objects this `Knock` does not go
  through, each with the reason. A skip of an `Entrance` that does not
  exist skips nothing, and the `Accepted` message notes it.
- `requests` are the `Knock`'s own, with the same fields as a class's.
  Their `.Path` is `/`.

A change to the `Ingress`, a class, or an `Entrance` expands the `Knock`
again on the next pass.

## 4. Check the result

```sh
kubectl -n example get knock site -o wide
```

`ACCEPTED` is `True` when the `Knock` expanded to requests, and
`PASSING` is `True` when every request passed on its last run. The wide
output adds the reason of each. When either is not `True`, follow the
`troubleshoot` skill.

`status.requests` lists every request the `Knock` runs, with its host,
`Entrance`, and URL:

```sh
kubectl -n example get knock site -o jsonpath='{range .status.requests[*]}{.entrance}{"\t"}{.url}{"\t"}{.name}{"\n"}{end}'
```

## Send a header from a Secret

A header takes its value from a key of a `Secret` in the `Knock`'s
namespace:

```yaml
headers:
  - name: Authorization
    valueFrom:
      secretKeyRef:
        name: probe-token
        key: header
```

Label the `Secret` first:

```sh
kubectl -n example label secret probe-token knock.guid.foo/readable=true
```

knock sends a `Secret`'s value only when the `Secret` is labelled
`knock.guid.foo/readable: "true"`, and a header that names any other
`Secret` fails its request as a config error. RBAC cannot limit a get to
some `Secret` objects, so knock's `ServiceAccount` can read every
`Secret` in the cluster, and anyone who may create a `Knock` could
otherwise have knock send a `Secret` of the `Knock`'s namespace to a
host of their choosing. The label is the `Secret` owner's consent. A
`Knock` reads `Secret` objects only in its own namespace.

knock reads the `Secret` on every run, so a rotated value takes effect
on the next one.

## Cover every Ingress host

knock exports `knock_uncovered_host{namespace, ingress, host}` as 1 for
each `Ingress` host that no `Knock` names or reaches, and
`KnockUncoveredHost` warns after 30 minutes. Either add a `Knock` for
the `Ingress`, or excuse its hosts with the reason:

```sh
kubectl -n example annotate ingress internal-tool knock.guid.foo/exempt="reached only from the VPN"
```

## Require a post-quantum key exchange

`response.keyExchange` is the set of TLS key exchange groups that pass,
named as Go's `tls.CurveID` names them:

```yaml
response:
  keyExchange: [X25519MLKEM768]
```

The handshake must have negotiated one of them, so a server that falls
back to a classical group, or to TLS 1.2, fails the request. With
`followRedirects`, knock checks the last hop. A request to an `http://`
URL fails, because it has no handshake to check.
