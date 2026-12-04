# 05, Metrics and alerts

Built on 2026-11-27, and the wait of `KnockDown` and `KnockMismatch`
changed to two intervals and a margin later that day. Recorded on
2026-12-04 from `README.md`, section "Metrics and alerts". The test
results were not recorded.

## From `README.md`, "Metrics and alerts"

Each request has six series, labelled `namespace`, `knock`, `host`,
`request`, `entrance`, and `gate`:

- `knock_request_success`: 1 when the last run met every expectation.
- `knock_request_status_code`: the status of the response the last run
  read, or 0 when no response arrived.
- `knock_request_last_run_timestamp_seconds`: when the last run finished.
- `knock_request_last_success_timestamp_seconds`: when the last run that
  passed finished, or when this replica began running the request, if
  none has passed since.
- `knock_request_duration_seconds`: how long it took.
- `knock_request_config_error`: 1 when knock could not send the request
  because of its configuration, such as a Secret it may not read. Such a
  run has no status code, so it never reads as a site that did not
  answer.

Each Knock has `knock_accepted` and, while accepted,
`knock_interval_seconds`. `knock_uncovered_host{namespace, ingress, host}`
is 1 for each Ingress host that no Knock names or reaches. The annotation
`knock.guid.foo/exempt: <reason>` on an Ingress excuses its hosts.

A series goes when its request, its Knock, or its host does. Only the
leader exports results, so a standby's scrape holds none.

The PrometheusRule first records each series without its pod, instance,
container, and endpoint, so an alert is about a request, and a failover
from one replica to the other neither resolves it nor restarts its wait.
It sorts each failure by what the request got:

| Alert | Fires when |
| --- | --- |
| `KnockAnsweredOpen` | A gate request failed with a 2xx or 3xx: the site answered, and the gate may be gone. |
| `KnockDown` | A request failed with no answer or a 5xx, and its last success is more than two intervals and a margin old. |
| `KnockMismatch` | A request failed with any other answer, such as a wrong redirect, and its last success is as old. |
| `KnockConfigError` | knock cannot send a request, such as for a Secret it may not read. |
| `KnockStale` | A request has not run in twice its Knock's interval. |
| `KnockNotAccepted` | A Knock is not accepted. |
| `KnockUncoveredHost` | An Ingress host has no Knock and no exemption. |
| `KnockAbsent` | No replica of knock leads, so nothing runs and no other alert can fire. |
| `KnockStuck` | The leader has finished no pass in five minutes. |

`KnockDown` and `KnockMismatch` measure an outage from the last success,
and fire once it is more than two of the Knock's intervals and a minute
old. That takes two failed runs in a row at any interval, so one failed
run that the next run recovers from pages nothing. At the default
interval, an outage pages about eight minutes after its first failed
run. `KnockAnsweredOpen` does not wait for a second run.
