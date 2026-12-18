import { network } from "hardhat";

// All tests and helpers must share one simulated chain. Modules that each await
// network.getOrCreate() can be evaluated concurrently and then create separate chains.
export const { ethers, networkHelpers, networkConfig } = await network.getOrCreate();
