# knock's metrics

Each replica serves `/metrics` and `/healthz` on the port `metrics`,
9200 unless `METRICS_PORT` sets another. `/healthz` fails while the
replica leads and has not yet listed what it watches. `metrics.go`
defines every series.

## Each request

Each request has six series, labelled `namespace`, `knock`, `host`,
`request`, `entrance`, and `gate`:

- `knock_request_success`: 1 when the last run met every expectation.
- `knock_request_status_code`: the status of the response the last run
  read, or 0 when no response arrived.
- `knock_request_last_run_timestamp_seconds`: when the last run finished.
- `knock_request_last_success_timestamp_seconds`: when the last run that
  passed finished, or when this replica began running the request, if
  none has passed since.
- `knock_request_duration_seconds`: how long it took, redirects and the
  body included.
- `knock_request_config_error`: 1 when knock could not send the request
  because of its configuration, such as a `Secret` it may not read. Such
  a run has no status code, so it never reads as a site that did not
  answer.

## Each Knock and each host

Each `Knock` has `knock_accepted` and, while accepted,
`knock_interval_seconds`. `knock_uncovered_host{namespace, ingress, host}`
is 1 for each `Ingress` host that no `Knock` names or reaches. The
annotation `knock.guid.foo/exempt: <reason>` on an `Ingress` excuses its
hosts.

A series goes when its request, its `Knock`, or its host does. Only the
leader exports results, so a standby's scrape holds none.

## knock itself

- `knock_leader`: 1 while this replica holds the `Lease` and does the
  work, and 0 while it waits as a standby. `KnockAbsent` fires when no
  replica exports 1.
- `knock_passes_total`: reconcile passes, labelled `cause` by what woke
  them: `start`, `event`, or `backstop`. `KnockStuck` fires when the
  leader has none in five minutes.
- `knock_reconcile_duration_seconds`: how long one reconcile pass over
  every `Knock` takes.
- `knock_reconcile_errors_total`: objects whose reconcile failed,
  labelled `kind`.
- `knock_watch_restarts_total`: watches that ended and opened again,
  labelled `resource`.
- `knock_status_writes_total`: status writes that landed, labelled
  `kind`.
- `knock_build_info`: the release knock runs, as the label `version` on a
  gauge that is always 1.

## The recording rules

The `PrometheusRule` records `knock:request_success`,
`knock:request_status_code`, `knock:request_last_run_timestamp_seconds`,
`knock:request_last_success_timestamp_seconds`,
`knock:request_config_error`, `knock:interval_seconds`,
`knock:accepted`, and `knock:uncovered_host`, each without the `pod`,
`instance`, `container`, and `endpoint` labels. The alerts read these.
