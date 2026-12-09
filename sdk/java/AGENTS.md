# Paladin Java SDK guidance

These instructions apply to `sdk/java/`

Java SDK feature branches and PRs target `java-sdk-main`. Merge SDK work there;
do not target repository `main` directly. Before opening or reviewing an SDK PR,
confirm that its base branch is `java-sdk-main` so its commit list contains only
that feature's changes.

## Structure and API conventions

The package layout is in [README.md](README.md#layout). - Any change to the folder structure layout in `sdk/java` project should Bydefault make the change in the current layout in the sdk/java/Readme.md

- Use JDK 21 and the `org.lfdt.paladin.sdk` group and package root.
- The five registered Gradle modules are `:sdk:java:core`, `:sdk:java:client`,
  `:sdk:java:domains`, `:sdk:java:testing`, and `:sdk:java:integration-test`.
  `core`, `client`, and `domains` are implemented. `integration-test` holds the
  opt-in `operatorE2E` live test. `testing` is still only `package-info.java`.
- Put primitives, ABI models, query models, and RPC DTOs in `core`. HTTP transport,
  namespace clients, and transaction builders belong in `client`. Domain helpers
  for Noto, Pente, and Zeto belong in `domains`.
- Shared build conventions live in `sdk/java/build.gradle`; module build files
  declare their additional dependencies. `settings.gradle` includes the five
  modules directly, so build and test them by module path. `:sdk:java:build` is
  not the whole SDK.
- Use Jackson with the shared `PaladinObjectMapper` for JSON handling. Preserve
  exact RPC method names, parameter order, JSON field names, and wire encodings.
- The HTTP transport uses JDK `java.net.http`; RPC calls return
  `CompletableFuture<T>`. Follow the existing unchecked `PaladinException` hierarchy
  for RPC, connection, timeout, and transaction errors.
- Consult `sdk/go/pkg/pldclient/`, `sdk/go/pkg/pldtypes/`, `sdk/go/pkg/pldapi/`, and
  `sdk/typescript/src/` for protocol context, and verify against the server contract.
  Write Java comments and Javadoc as standalone SDK documentation; avoid comments
  such as "mirror Go" or "same as TypeScript".
- For RPC DTOs, flatten embedded fields when the wire format is flat. Avoid
  combining `@JsonUnwrapped` with `@JsonCreator` on deserialized result types.
  Preserve explicitly nested objects where required by the RPC schema.
- State-store query methods must pass the trailing `StateStatusQualifier` in the
  correct position; test the wire parameters rather than copying client quirks.

## Quality gates

Run Gradle commands from the repository root:

```sh
./gradlew :sdk:java:core:test :sdk:java:client:test
./gradlew :sdk:java:core:test --tests 'org.lfdt.paladin.sdk.core.query.QueryBuilderTest'
./gradlew :sdk:java:core:check :sdk:java:client:check
./gradlew :sdk:java:core:spotlessApply :sdk:java:client:spotlessApply
```

Substitute the affected module paths when working elsewhere in the SDK. Run its
`check` task before considering a code change ready; `test` alone does not exercise
all quality gates.

- **Spotless:** standard Google Java Format (2 spaces), import ordering, unused
  import removal, final newlines, and the configured Apache-2.0 license header.
  Inspect formatter diffs and keep unrelated formatting changes out of the task.
- **Checkstyle:** declare unmodified parameters and local variables `final`, as
  required by `config/checkstyle/checkstyle.xml`; zero warnings are allowed.
- **Javadoc:** every public API member needs complete documentation, including
  constructors, factories, getters, and builder setters. `check` runs Javadoc with
  `-Xdoclint:all -Werror`.
- **JaCoCo:** `check` enforces the instruction-coverage floor in
  `sdk/java/build.gradle` (currently 0.96). That file is the source of truth.
  Preserve the coverage ratchet; do not lower the threshold to accommodate new code.

Use JUnit 5. Add core DTO serialization/deserialization tests in `core` itself:
tests in `client` do not count toward the `core` coverage bundle. Cover meaningful
equality, defaults, invalid enum values, and error/parameter behavior as appropriate.
Review branch coverage as well as instruction coverage for DTOs. Avoid contrived
tests for unreachable catches or compiler-generated behavior solely to raise coverage.

Reports are under each module's `build/reports/tests/test/` and
`build/reports/jacoco/test/html/`; generated API docs are under `build/docs/javadoc/`.
