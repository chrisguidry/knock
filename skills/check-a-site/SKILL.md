---
name: check-a-site
description: Declare the Entrances, KnockClasses, and Knocks that check a web site from outside, such as that it answers, that plain http redirects to https, that its sign-in gate is still closed, or that its TLS handshake uses a post-quantum key exchange, send a header from a Secret, and cover or exempt every Ingress host. Use when adding a site to knock, writing a Knock, a KnockClass, or an Entrance, checking a sign-in page, sending a token header, or clearing a KnockUncoveredHost alert.
---

# Check a site

You check a site with three resources in the group
`knock.guid.foo/v1`:

- An `Entrance` is a way in: the internet, the ingress controller's LAN
  address, or a public proxy. It is cluster-scoped.
- A `KnockClass` holds requests that many sites share, such as "this
  path shows the sign-in page". It is cluster-scoped.
- A `Knock` names an `Ingress`, the classes to run on its hosts and on
  which paths, and requests of its own. It lives in the `Ingress`'s
  namespace.

Every request runs on every host of the `Knock`'s `Ingress`, through
every `Entrance` that carries the request's scheme. [`requests.md`](requests.md)
lists each field of a request. `deploy/examples/` in the repository has
one file of each kind.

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
visitor would. An `Entrance` with an `address` dials that host, or
host:port, in place of the request's host. An address with no port
takes the URL's port.

The URL does not change, so the `Host` header and the TLS server name
stay the request's host. A followed redirect to the same host, on any port, dials the
address too. A redirect to another host, such as a sign-in page on its
own domain, resolves that host as any visitor would.

`tlsVerify: false` accepts any certificate for the request's own host,
whether or not the `Entrance` sets an `address`. Use it for an address whose certificate does not name the hosts behind
it. A redirect to another host still verifies that host's certificate.
`schemes` lists what the `Entrance` carries: `http`, `https`, or both
when empty.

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

A request's `name` and several of its other fields are
[Go templates](https://pkg.go.dev/text/template) that read `.Host` and
`.Path`. A class that runs on several paths puts `{{.Path}}` in its
`name`, because the name must be unique on each host and `Entrance`.
`requests.md` lists the fields that take templates.

`gate: true` marks a request that proves a sign-in gate stands in front
of the site. When it fails with a 2xx or 3xx answer, the site answered
and its gate may be gone, so `KnockAnsweredOpen` pages within minutes.
Any other failed answer waits for a second failed run.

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

- `ingressRef` names an `Ingress` in the `Knock`'s namespace. The
  requests run on the hosts of its rules. A wildcard host such as
  `*.example.com` names no host to send to, so knock leaves it out. A
  `Knock` with no `Ingress` runs each request once, on the host its URL
  names.
- `interval` is how often each request runs: `5m` unless set, and at
  least `1m`.
- `classes` names each class, alone or with the `paths` to run it on. A
  class with no paths runs on `/`.
- `skipEntrances` names each `Entrance` this `Knock` does not go
  through, with the reason. A skip of an `Entrance` that does not exist
  skips nothing, and the `Accepted` message notes it.
- `requests` are the `Knock`'s own, with the same fields as a class's.
  Their `.Path` is `/`.

A change to the `Ingress`, a class, or an `Entrance` expands the `Knock`
again on the next pass.

## 4. Check the result

```sh
kubectl -n example get knock site -o wide
```

`ACCEPTED` is `True` when the `Knock` expanded to requests. `PASSING`
is `True` when every request passed on its last run. The wide output
adds the reason of each. When either is not `True`, follow the
`troubleshoot` skill.

`status.requests` lists every request the `Knock` runs, with its host,
`Entrance`, and URL:

```sh
kubectl -n example get knock site -o jsonpath='{range .status.requests[*]}{.entrance}{"\t"}{.url}{"\t"}{.name}{"\n"}{end}'
```

## Send a header from a Secret

A header can take its value from a key of a `Secret`:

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

knock sends a `Secret`'s value only when the `Secret` has the label
`knock.guid.foo/readable: "true"`. A header that names any other
`Secret` fails its request as a config error. A `Knock` reads `Secret`
objects only in its own namespace.

knock's `ServiceAccount` can read every `Secret` in the cluster. Without
the label, anyone who may create a `Knock` could have knock send any
`Secret` of that namespace to any host.

knock reads the `Secret` on every run, so a rotated value takes effect
on the next run.

## Cover every Ingress host

knock exports `knock_uncovered_host{namespace, ingress, host}` as 1 for
each `Ingress` host that no `Knock` names or reaches.
`KnockUncoveredHost` warns after 30 minutes. Add a `Knock` for the
`Ingress`, or excuse its hosts with the reason:

```sh
kubectl -n example annotate ingress internal-tool knock.guid.foo/exempt="reached only from the VPN"
```

## Require a post-quantum key exchange

`response.keyExchange` lists the TLS key exchange groups that pass, by
the names of Go's [`tls.CurveID`](https://pkg.go.dev/crypto/tls#CurveID):

```yaml
response:
  keyExchange: [X25519MLKEM768]
```

A server that falls back to a classical group, or to TLS 1.2, fails the
request. `requests.md` says how it treats redirects and `http://` URLs.
