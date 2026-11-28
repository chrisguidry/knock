#!/usr/bin/env bash
# The claims this test proves. Each assert_* function is one claim; the
# check_* functions under it are what retry (e2e/lib/common.sh) polls
# until it holds or times out.

# knock_condition prints one condition's FIELD (status, reason, or
# message) of a Knock.
knock_condition() {
  local name=$1 kind=$2 field=$3
  kubectl -n "$KNOCK_NS" get knock "$name" -o jsonpath="{.status.conditions[?(@.type==\"$kind\")].$field}"
}

check_condition() {
  local name=$1 kind=$2 want=$3 reason=${4:-} status got_reason
  status=$(knock_condition "$name" "$kind" status)
  got_reason=$(knock_condition "$name" "$kind" reason)
  if [ "$status" != "$want" ] || { [ -n "$reason" ] && [ "$got_reason" != "$reason" ]; }; then
    echo "Knock $name $kind=$status ($got_reason), want $want ${reason:+($reason)}"
    kubectl -n "$KNOCK_NS" get knock "$name" -o yaml
    return 1
  fi
}

assert_accepted_states() {
  retry "Knock site Accepted=True" 60 check_condition site Accepted True Accepted
  retry "Knock teapot Accepted=True" 60 check_condition teapot Accepted True Accepted
  retry "Knock missing-class Accepted=False, ClassNotFound" 60 check_condition missing-class Accepted False ClassNotFound
  log "ok: site and teapot are accepted, missing-class is refused for its class"
}

assert_passing_states() {
  retry "Knock site Passing=True" 90 check_condition site Passing True RequestsPassed
  retry "Knock teapot Passing=False" 90 check_condition teapot Passing False RequestsFailed
  log "ok: site passes, teapot fails"
}

# leader prints the name of the pod that holds the Lease. A holder's
# identity is its pod name, an underscore, and a random suffix.
leader() {
  kubectl -n knock get lease knock -o jsonpath='{.spec.holderIdentity}' | cut -d_ -f1
}

# metrics prints the leader's metrics, read through the API server's
# pod proxy.
metrics() {
  kubectl get --raw "/api/v1/namespaces/knock/pods/$(leader):9200/proxy/metrics"
}

check_metric() {
  local want=$1 scraped
  scraped=$(metrics)
  grep -qF "$want" <<<"$scraped" || { echo "no sample $want in:"; grep '^knock_' <<<"$scraped"; return 1; }
}

check_no_metric() {
  local unwanted=$1
  ! metrics | grep -qF "$unwanted"
}

assert_metrics() {
  retry "the site's request series" 60 check_metric \
    'knock_request_success{entrance="api",gate="false",host="site.example.com",knock="site",namespace="example",request="/version answers"} 1'
  retry "the teapot's status code" 60 check_metric \
    'knock_request_success{entrance="api",gate="false",host="teapot.example.com",knock="teapot",namespace="example",request="the API server is a teapot"} 0'
  retry "the refused Knock's series" 60 check_metric 'knock_accepted{knock="missing-class",namespace="example"} 0'
  retry "the uncovered host" 60 check_metric \
    'knock_uncovered_host{host="forgotten.example.com",ingress="forgotten",namespace="example"} 1'
  retry "no series for the exempt host" 10 check_no_metric 'host="private.example.com"'
  log "ok: the leader exports each request's result, the refused Knock, and the uncovered host"
}

# assert_failover deletes the leader's pod. The standby takes the Lease,
# runs every request, and exports the results.
assert_failover() {
  local old
  old=$(leader)
  kubectl -n knock delete pod "$old" --wait=false >/dev/null
  retry "a new leader" 60 new_leader "$old"
  retry "the new leader's results" 90 check_metric \
    'knock_request_success{entrance="api",gate="false",host="site.example.com",knock="site",namespace="example",request="/version answers"} 1'
  log "ok: a new leader took over from $old and exports results"
}

new_leader() {
  local old=$1 current
  current=$(leader)
  [ -n "$current" ] && [ "$current" != "$old" ] || { echo "leader is still ${current:-nobody}"; return 1; }
}

print_diagnostics() {
  echo "===== knock log =====" >&2
  kubectl -n knock logs -l app=knock --prefix --tail=2000 >&2 2>&1 || true
  echo "===== kubectl get =====" >&2
  kubectl -n "$KNOCK_NS" get knocks -o wide >&2 2>&1 || true
  kubectl -n knock get deployments,pods,leases >&2 2>&1 || true
}
