# The fields of a request

A request is one item of a `KnockClass`'s or a `Knock`'s
`spec.requests`. Both take the same fields.

- `name` is required. It names the request in the series and in the
  `Passing` condition, so it must be unique on each host and `Entrance`
  after its template runs. A class that runs on several paths puts
  `{{.Path}}` in its name.
- `url` is the http or https URL to GET.
- `headers` are sent with the request, each with a `value` or a
  `valueFrom.secretKeyRef` in the `Knock`'s namespace. A header named
  `Host` sets the `Host` header.
- `followRedirects: true` follows redirects and judges the last
  response. Without it, the request judges the first response, so it can
  expect a 301 and its `Location`.
- `entrances` limits the request to the `Entrance` objects it names.
  Without it, the request goes through every `Entrance` that carries its
  scheme.
- `gate: true` marks a request that proves a sign-in gate stands in
  front of the site. A failure with a 2xx or 3xx answer pages
  `KnockAnsweredOpen` within minutes.
- `response.status` lists the statuses that pass: any 2xx or 3xx when
  empty.
- `response.headers` are the headers the response must have, each with
  exactly that value. A header that appears more than once passes when
  any of its values matches.
- `response.bodyContains` is text that the first MiB of the body must
  contain.
- `response.keyExchange` lists the TLS key exchange groups that pass,
  such as `X25519MLKEM768`. The handshake must have negotiated one of
  them. knock reads the connection that carried the response, so with
  `followRedirects` it checks the last hop. A request to an `http://`
  URL fails, because it has no handshake to check.

`name`, `url`, each header's value, and the response's `headers` and
`bodyContains` are [Go templates](https://pkg.go.dev/text/template).
They read `.Host`, a host of the `Knock`'s `Ingress`, and `.Path`, a
path the `Knock` gives the class, or `/` for a `Knock`'s own request. A
template that reads any other field refuses the `Knock`.

Each run opens a new connection. One request has 10 seconds, the dial
and the body included. A site that sends its status and headers and
then stalls past that counts as no answer.
