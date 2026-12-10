# Paladin

> [!CAUTION]
> **Security advisory: BN254 curve (6 December 2026)**
>
> The Ethereum Foundation has [warned](https://blog.ethereum.org/2026/12/06/bn254-security-warning) that all communities should create a migration plan to move away from the BN254 elliptic curve, to stronger curves (such as BLS12-381).
>
> Paladin is a pluggable wallet/vault technology, and as such has **no exposure to this advisory** in its core operation.
> 
> Ethereum privacy-preserving smart contracts on-chain, and the corresponding wallet domain modules for Paladin, choose their own cryptography as follows:
>
> - Domain modules **not affected**, which have no utilization of BN254 are:
>     - NOTO ✅ - uses only standard Ethereum core cryptography
>     - PENTE ✅ - uses only standard Ethereum core cryptography
> 
> - Domain modules **potentially affected**, for which consideration should be applied:
>     - RAILGUN ⚠️ - uses BN254 as directly highlighted in the EF advisory
>     - ZETO ⚠️ - uses BN254 in existing modular Zero Knowledge Proof (ZKP) circuit templates
>     - PANURUS ⚠️ - supports both BN254 (affected) and BLS12-381 (unaffected)

Paladin brings true programmable privacy to the world's most popular smart contract platform.

![Paladin](doc-site/docs/images/paladin_overview.svg)

## Releases

Paladin currently has two release streams:

- `main` - this is where stable releases are available, with regular releases occurring at least once per month
- `v1-develop` - tracking some large upgrades that are planned as part of a V1.0 release

The primary themes for the upcoming V1.0 release are:
- Upgrades to the orchestration engine to support advanced features such as M of N endorsement policies for privacy groups
- Additional standardization of the token interfaces across notarized and ZKP backed tokens

You can track the progress towards this next project milestone here: https://github.com/orgs/LFDT-Paladin/projects/3

Keep an eye on discussion on the [paladin-maintainers channel in Discord](https://discord.com/channels/905194001349627914/1332404027052392488) for updates on progress with the release and discussion of any key features being worked. If you have questions about the release and timings please drop questions in that channel.

## Documentation

Read the official [documentation](https://LFDT-Paladin.github.io/paladin/head)
for more details on Paladin.

Join the discussion in the "paladin" channel on the
Linux Foundation Decentralized Trust [Discord server](https://discord.com/channels/905194001349627914/1303371167020879903).

![Paladin](doc-site/docs/images/paladin_runtime.svg)

## Getting started with Paladin

Get a 3-node Paladin network running with Besu on your laptop with the
[Getting Started](https://LFDT-Paladin.github.io/paladin/head/getting-started/installation)
guide.

![Paladin](doc-site/docs/images/paladin_deployment.svg)

## Development

### Building locally

Install the following pre-requisites:

- JDK - <https://adoptium.net/download/>, requires version 17 or above
- Protoc - <https://grpc.io/docs/protoc-installation/>
- Docker - <https://docs.docker.com/compose/install/>
- npm/NodeJS - <https://nodejs.org/en/download/package-manager>
- Go - https://go.dev/doc/install

Then run the following command to build Paladin via [Gradle](https://gradle.org/):

```shell
./gradlew build
```

### Running a full development environment

Check out the operator readme:

- [operator/README.md](operator/README.md)

### Contributing

We welcome community contributions! Please review the [guidelines](https://www.lfdecentralizedtrust.org/how-to-contribute)
for contributing to Linux Foundation Decentralized Trust projects.

If you're looking for somewhere to help, you can begin by looking through
[open issues](https://github.com/LFDT-Paladin/paladin/issues), or join
the conversation on [Discord](https://discord.com/channels/905194001349627914/1303371167020879903).
