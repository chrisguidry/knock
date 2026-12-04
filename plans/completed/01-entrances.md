# 01, Entrances

Built on 2026-11-27. Recorded on 2026-12-04 from `README.md`, its
opening and section "Entrances". The test results were not recorded.

## From `README.md`, the opening

A site's requests come from three resources:

- An `Entrance` is a way in: the internet, the LAN address of the ingress
  controller, or a public proxy.
- A `KnockClass` holds requests that many sites share, such as "this path
  shows the sign-in page".
- A `Knock` names an Ingress, the classes to run on its hosts and on which
  paths, and requests of its own.

Every request runs on every host of the Knock's Ingress, through every
Entrance that carries the request's scheme.

## From `README.md`, "Entrances"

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
