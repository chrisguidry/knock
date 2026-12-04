# 04, The Knock and its status

Built on 2026-11-27. Recorded on 2026-12-04 from `README.md`, sections
"Knocks" and "Status". The test results were not recorded.

## From `README.md`, "Knocks"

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

## From `README.md`, "Status"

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
