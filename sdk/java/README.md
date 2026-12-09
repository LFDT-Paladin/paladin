# Paladin Java SDK

This is the official Java SDK for building client applications that talk to Paladin nodes.

Currently, the core modules are already merged in main but the sdk is not published on the maven central 

The Java client for Paladin nodes. Applications call a node over HTTP and WebSocket JSON-RPC. Start from `PaladinClient` in `client`.

## Layout

```text
sdk/java/
├── build.gradle                 shared JDK 21 and check configuration
├── core/src/main/java/org/lfdt/paladin/sdk/core/
│   ├── abi/                     ABI models
│   ├── types/                   hex and address primitives
│   ├── json/                    shared Jackson mapper
│   ├── query/                   state-store query builder
│   ├── transaction/             receipts, inputs, listeners
│   ├── statestore/              state records and schemas
│   ├── privacygroup/            privacy-group models
│   ├── key/                     wallet and verifier types
│   ├── blockindex/              indexed blocks and events
│   ├── registry/                registry entries
│   ├── transport/               reliable-message types
│   └── domain/                  domain invoke payloads
├── client/src/main/java/org/lfdt/paladin/sdk/client/
│   ├── PaladinClient.java       entry point
│   ├── rpc/                     HTTP JSON-RPC transport
│   ├── websocket/               subscription client
│   ├── tx/                      transaction builder
│   ├── config/                  connection and retry settings
│   ├── exception/               SDK exceptions
│   ├── ptx/                     transaction namespace
│   ├── keymgr/                  key manager namespace
│   ├── registry/                registry namespace
│   ├── transport/               transport namespace
│   ├── blockindex/              block index namespace
│   ├── statestore/              state store namespace
│   └── privacygroup/            privacy-group namespace
├── domains/src/main/java/org/lfdt/paladin/sdk/domains/
│   ├── noto/
│   ├── pente/
│   └── zeto/
├── testing/                     test utilities
└── integration-test/            live operatorE2E test
```

## Build

Requires JDK 21. From the repository root, these five tasks build the SDK. `settings.gradle` includes the modules directly, so `:sdk:java:build` does not.

```shell
./gradlew :sdk:java:core:build :sdk:java:client:build :sdk:java:domains:build :sdk:java:testing:build :sdk:java:integration-test:build
```
