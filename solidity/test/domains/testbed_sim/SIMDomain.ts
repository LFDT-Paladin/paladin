import { expect } from "chai";
import { ethers, networkHelpers } from "../../helpers/network";

describe("SIMDomain", function () {

  async function simDomainSetup() {
    const [deployer, notary] = await ethers.getSigners();

    const SIMDomain = await ethers.getContractFactory("SIMDomain");
    const simDomain = await SIMDomain.connect(deployer).deploy();

    return { simDomain, notary };
  }

  const randBytes32 = () => "0x" + Buffer.from(ethers.randomBytes(32)).toString('hex');

  describe("Factory", function () {
    it("should deploy a new smart contract and emit an event", async function () {
      const { simDomain, notary } = await networkHelpers.loadFixture(simDomainSetup);
      const abiCoder = ethers.AbiCoder.defaultAbiCoder();
      const SIMDomain = await ethers.getContractFactory("SIMDomain");
      
      // Invoke the factory function to create the actual SIMToken
      const SIMTokenFactory = await ethers.getContractFactory("SIMToken");
      const deployTxId = randBytes32();
      const factoryTX = await (await simDomain.newSIMTokenNotarized(deployTxId, notary, 'my/notary')).wait();
      expect(factoryTX?.logs).to.have.lengthOf(1);

      // It should emit an event declaring its existence, linking back to the domain
      const deployEvent = SIMDomain.interface.parseLog(factoryTX!.logs[0])
      expect(deployEvent?.name).to.equal('PaladinRegisterSmartContract_V0');
      expect(deployEvent?.args.toObject()["txId"]).to.equal(deployTxId);
      expect(deployEvent?.args.toObject()["config"]).to.equal(abiCoder.encode(['string'], ['my/notary']));
      const deployedAddr = deployEvent?.args.toObject()["instance"];
      
      // Now we have the token - create a client for it using the notary address
      const SIMToken = await ethers.getContractAt("SIMToken", deployedAddr);
      const simToken = SIMToken.connect(notary);

      // Invoke against it an expect an event
      const SINGLE_FUNCTION_SELECTOR = ethers.keccak256(ethers.toUtf8Bytes("SIMToken()"));
      const txId = randBytes32();
      const signature = randBytes32();
      const inputs = [randBytes32(), randBytes32()];
      const outputs = [randBytes32(), randBytes32()];
      const payload = abiCoder.encode(['bytes32', 'bytes32[]', 'bytes32[]'], [signature, inputs, outputs]);
      await expect(simToken.paladinExecute_V0(txId, SINGLE_FUNCTION_SELECTOR, payload)).to.
        emit(simToken, "UTXOTransfer")
        .withArgs(
          txId,
          inputs,
          outputs,
          signature
        );
    });
  });
});
