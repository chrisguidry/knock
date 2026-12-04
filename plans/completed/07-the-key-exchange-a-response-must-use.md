# 07, The key exchange a response must use

Built on 2026-12-03. Recorded on 2026-12-04 from `README.md`, section
"KnockClasses". The test results were not recorded.

## From `README.md`, "KnockClasses"

- `response.keyExchange` is the set of TLS key exchange groups that pass,
  named as Go's `tls.CurveID` names them, such as `X25519MLKEM768`. The
  handshake must have negotiated one of them, so a server that falls back
  to a classical group, or to TLS 1.2, fails the request. knock reads the
  connection that carried the response, so with `followRedirects` it
  checks the last hop. A request to an `http://` URL fails, because it has
  no handshake to check.
