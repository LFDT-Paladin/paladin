import { copyFile } from 'copy-file';
import path from 'path';

await copyFile('../../solidity/artifacts/contracts/domains/pente/PentePrivacyGroup.sol/PentePrivacyGroup.json', 'src/domains/abis/PentePrivacyGroup.json');

await copyFile('../../solidity/artifacts/contracts/domains/interfaces/INoto.sol/INoto.json', 'src/domains/abis/INoto.json');

await copyFile('../../solidity/artifacts/contracts/domains/interfaces/INotoPrivate.sol/INotoPrivate.json', 'src/domains/abis/INotoPrivate.json');

await copyFile('../../solidity/artifacts/contracts/domains/interfaces/IZetoFungible_V1.sol/IZetoFungible_V1.json', 'src/domains/abis/IZetoFungible_V1.json');

// IZetoNonFungible_V0 is the only non-fungible private ABI (mint/transfer, no lock lifecycle). The _V0 suffix names
// the private ABI shape, not the zeto release; the non-fungible tokens are still shipped in zeto v0.5.1.
await copyFile('../../solidity/artifacts/contracts/domains/interfaces/IZetoNonFungible_V0.sol/IZetoNonFungible_V0.json', 'src/domains/abis/IZetoNonFungible.json');

// the SDK only supports the latest Zeto version.
// Keep this root aligned with zetoVersions[].zkpRoot in domains/zeto/build.gradle.
const zetoZkpRoot = '../../domains/zeto/zkp/v0.5.1/artifacts/contracts';

await copyFile(path.join(zetoZkpRoot, 'zeto_anon.sol/Zeto_Anon.json'), 'src/domains/abis/Zeto_Anon.json');
await copyFile(path.join(zetoZkpRoot, 'lib/interfaces/IZetoKyc.sol/IZetoKyc.json'), 'src/domains/abis/IZetoKyc.json');
await copyFile(path.join(zetoZkpRoot, 'erc20.sol/SampleERC20.json'), 'src/domains/abis/SampleERC20.json');
