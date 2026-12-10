#!/usr/bin/env bash
# Waits until an application can download a module version: the module proxy
# serves it and the checksum database has its hash.
#
# The proxy and the checksum database keep a "no such version" answer for
# about one minute. A request made immediately after the tag is pushed can get
# that answer, and then each build that needs the version fails until the
# answer expires. Thus this script waits before the first request and between
# requests.
#
# usage: wait-for-module.sh <module path> <version>
#        for example wait-for-module.sh github.com/cronitorio/cronitor-go/v2 v2.1.0
# WAIT_SECONDS (default 60) and WAIT_ATTEMPTS (default 12) change the timing.
set -euo pipefail

module=${1:?usage: wait-for-module.sh <module path> <version>}
version=${2:?usage: wait-for-module.sh <module path> <version>}
wait_seconds=${WAIT_SECONDS:-60}
attempts=${WAIT_ATTEMPTS:-12}

work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT
# An empty module cache, so that each attempt asks the network.
export GOWORK=off GOFLAGS=-modcacherw GOMODCACHE="${work}/cache"

for attempt in $(seq 1 "${attempts}"); do
  sleep "${wait_seconds}"
  if output=$(cd "${work}" && go mod download "${module}@${version}" 2>&1); then
    echo "${module}@${version} is published (attempt ${attempt})."
    exit 0
  fi
  echo "attempt ${attempt} of ${attempts}: ${output}"
done

echo "${module}@${version} is not available from the module proxy. Do not tag the integration modules until it is; see RELEASING.md."
exit 1
