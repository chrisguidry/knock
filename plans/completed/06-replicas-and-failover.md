# 06, Replicas and failover

Built on 2026-11-27. Recorded on 2026-12-04 from `README.md`, section
"Replicas and failover". The test results were not recorded.

## From `README.md`, "Replicas and failover"

Two replicas run, and the one that holds the Lease `knock` in its
namespace sends the requests. When it stops, the standby takes the Lease,
lists everything, and every request is due at once. The old leader deletes
its result series as it stops leading.
