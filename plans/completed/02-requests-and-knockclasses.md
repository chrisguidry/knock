# 02, Requests and KnockClasses

Built on 2026-11-27. Recorded on 2026-12-04 from `README.md`, section
"KnockClasses". The `keyExchange` field is in
`07-the-key-exchange-a-response-must-use.md`. The test results were not
recorded.

## From `README.md`, "KnockClasses"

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
