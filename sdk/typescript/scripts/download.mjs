// download the zeto contracts
import { downloadFile, extractFile } from './util.mjs';

// The SDK only supports the latest Zeto version.
// Keep this aligned with zetoVersions[].contractsUrl in domains/zeto/build.gradle.
export async function downloadZetoAbis(zetoVersion = 'v0.5.1') {

    const zetoOrg = 'LFDT-Paladin';
    const filename = `zeto-contracts.tar.gz`;
    const url = `https://github.com/${zetoOrg}/zeto/releases/download/${zetoVersion}/${filename}`;
    const tmpFilePath = await downloadFile(url, filename);
    const tmpDir = await extractFile(tmpFilePath);
    return tmpDir;
}

// download the paladin contracts
export async function downloadPaladinAbis(paladinVersion = 'latest') {
    const paladinOrg = 'LFDT-Paladin';
    const filename = `abis.tar.gz`;
    let url;
    if (paladinVersion === "latest") {
        url = `https://github.com/${paladinOrg}/paladin/releases/latest/download/${filename}`;
    } else {
        url = `https://github.com/${paladinOrg}/paladin/releases/download/${paladinVersion}/${filename}`;
    }
    const tmpFilePath = await downloadFile(url, filename);
    const tmpDir = await extractFile(tmpFilePath, 'abis');
    return tmpDir;
}