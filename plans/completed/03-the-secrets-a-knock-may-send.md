# 03, The Secrets a Knock may send

Built on 2026-11-27. Recorded on 2026-12-04 from `README.md`, section
"Secrets". The test results were not recorded.

## From `README.md`, "Secrets"

knock sends a Secret's value only when the Secret is labelled
`knock.guid.foo/readable: "true"`, and a header that names any other
Secret fails its request as a config error. RBAC cannot limit a get to
some Secrets, so knock's ServiceAccount can read every Secret in the
cluster, and anyone who may create a Knock could otherwise have knock
send a Secret of the Knock's namespace to a host of their choosing. The
label is the Secret owner's consent. A Knock reads Secrets only in its
own namespace.
