#!/usr/bin/env bash
# Builds an integration module the way an application gets it.
#
# In this repository every integration module has a replace directive that
# points the core module at the checkout. Go ignores that directive when the
# module is a dependency: an application gets the core version named in the
# module's require line. This script checks that the module builds that way.
#
#   released     the required core version is published: the module is built
#                and tested without its replace directive, against that
#                version from the module proxy.
#   pre-release  the required core version is not published yet (see
#                RELEASING.md): a scratch application that depends on the
#                module is built with the module and the core both replaced
#                by this checkout. That is what the application will get
#                once the core is tagged from this commit.
#
# usage: consumer-build.sh <module directory>, for example consumer-build.sh gin
set -euo pipefail

module_dir=${1:?usage: consumer-build.sh <module directory>}
core=github.com/cronitorio/cronitor-go/v2
root=$(cd "$(dirname "$0")/../.." && pwd)
src="${root}/${module_dir}"
[ -f "${src}/go.mod" ] || { echo "${module_dir} is not a module directory"; exit 2; }

module=$(cd "${src}" && go list -m)
required=$(cd "${src}" && go list -m -f '{{.Version}}' "${core}")
go_version=$(sed -n 's/^go //p' "${src}/go.mod")
work=$(mktemp -d)
trap 'rm -rf "${work}"' EXIT
export GOFLAGS=-mod=mod GOWORK=off

# Ask the module proxy, as an application's build would. Only "there is no
# such version" means pre-release; any other failure fails the check.
mkdir "${work}/query"
if lookup=$(cd "${work}/query" && go list -m "${core}@${required}" 2>&1); then
  released=true
elif echo "${lookup}" | grep -Eq 'unknown revision|404 Not Found|410 Gone'; then
  released=false
else
  echo "could not look up ${core}@${required}:"; echo "${lookup}"; exit 1
fi

if [ "${released}" = true ]; then
  echo "MODE released: ${core}@${required} is published. Building ${module} without its replace directive."
  cp -R "${src}" "${work}/module"
  cd "${work}/module"
  go mod edit -dropreplace="${core}"
  go build ./...
  go vet ./...
  go test ./...
else
  echo "MODE pre-release: ${core}@${required} is not published yet. Building a scratch application against this checkout."
  mkdir "${work}/app"
  cd "${work}/app"
  cat > go.mod <<MOD
module example.com/consumer

go ${go_version}

require (
	${core} ${required}
	${module} v0.0.0
)

replace ${core} => ${root}

replace ${module} => ${src}
MOD
  cat > main.go <<GO
package main

import (
	_ "${core}"
	_ "${module}"
)

func main() {}
GO
  go mod tidy
  go build ./...
  go vet ./...
fi
echo "consumer build of ${module} passed"
