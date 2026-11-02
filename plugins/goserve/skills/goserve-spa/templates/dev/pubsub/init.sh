#!/bin/sh
# Copied from GUser (github.com/llorenzinho/guser, dev/pubsub/init.sh).
# Creates the topics and subscriptions of the local stack on the Pub/Sub
# emulator (REST API). Idempotent: 409 = exists. The emulator keeps nothing
# across restarts, so compose runs this at every start.
#
#   guser-dev/guser-events            GUser outbox events (+ -dlq)
#   guser-dev/guser-events-debug      pull subscription to inspect events
#   gotifier-dev/notifications        Gotifier queue, pushed to Gotifier
set -eu

HOST="${PUBSUB_EMULATOR_HOST:-pubsub:8085}"
GOTIFIER_PUSH="${GOTIFIER_PUSH_ENDPOINT:-http://gotifier:8080/notify/v1/pubsub/push}"

put() {
  code=$(curl -s -o /tmp/out -w '%{http_code}' -X PUT -H 'Content-Type: application/json' -d "$2" "http://${HOST}/v1/projects/$1")
  case "$code" in
    200) echo "created $1" ;;
    409) echo "exists  $1" ;;
    *) echo "PUT $1: HTTP $code: $(cat /tmp/out)" >&2; exit 1 ;;
  esac
}

put guser-dev/topics/guser-events '{}'
put guser-dev/topics/guser-events-dlq '{}'
put guser-dev/subscriptions/guser-events-debug '{"topic": "projects/guser-dev/topics/guser-events"}'

put gotifier-dev/topics/notifications '{}'
put gotifier-dev/topics/notifications-dlq '{}'
put gotifier-dev/subscriptions/notifications-push "{
  \"topic\": \"projects/gotifier-dev/topics/notifications\",
  \"ackDeadlineSeconds\": 60,
  \"pushConfig\": {\"pushEndpoint\": \"${GOTIFIER_PUSH}\"}
}"
