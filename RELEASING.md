# Releasing

This repository holds nine Go modules: the core module `github.com/cronitorio/cronitor-go/v2` at the root, and one module per integration in `gin`, `echo`, `echov5`, `fiber`, `fiberv3`, `laravel`, `logrus` and `zap`. Each has its own tags.

## Why the order matters

Every integration module names the core version it needs in the `require` line of its `go.mod`, and has a `replace` directive that points the core at this checkout:

```
require github.com/cronitorio/cronitor-go/v2 v2.1.0

replace github.com/cronitorio/cronitor-go/v2 => ../
```

The `replace` only works inside this repository. Go ignores it when the module is a dependency of an application, which then gets the core version of the `require` line. So an integration module can only be built by its users once that core version is tagged, and the core is always released first.

## Order

1. **Core.** Set `Version` in `version.go`, move the `Unreleased` section of `CHANGELOG.md` under the new version, and merge. Then run the `Release` workflow with that version (or push the tag `vX.Y.Z`). The workflow tests the core and every integration module at that commit, and refuses to tag when an integration module requires a core version newer than the one being released.
2. **Check.** Wait until the `Release` run is green: its last step waits until the module proxy and the checksum database serve the new version. Do not tag an integration module before that; a build that asks for the version too early gets "unknown revision", and the proxy keeps that answer for about a minute. Then re-run the `consumer` job of the `Test` workflow on `main`. Its log must say `MODE released` for every module: it has built each integration module without its `replace` directive, against the core version from the module proxy.
3. **Integrations.** Tag each integration module that changed, with the directory as the prefix:

   ```
   git tag gin/v0.1.0 && git push origin gin/v0.1.0
   ```

   The `Release` workflow tests the module, builds it against the published core, and fails when the core version it requires is not published. Integration modules are versioned on their own, starting at `v0.1.0`; they do not follow the core's version.

The first release of the integration modules needs core `v2.1.0`, the first version with scopes, `Middleware` and `RunWithScope`.

## When an integration needs a new core API

Change its `require` line to the next core version, the one that will have the API. The `replace` directive keeps the repository building. Until that version is tagged, the `consumer` job says `MODE pre-release` and builds a scratch application with the core and the integration module both replaced by the checkout, which is what users get after step 1.
