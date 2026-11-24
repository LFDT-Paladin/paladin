// SPDX-License-Identifier: Apache-2.0
pragma solidity ^0.8.20;

/**
 * @title IZetoFungible_V1
 * @dev ABI for the Zeto domain transaction interface, specifically implemented in Go.
 *      Note: This interface is not meant for direct implementation in smart contracts.
 */
interface IZetoFungible_V1 {
    struct TransferParam {
        string to;
        uint256 amount;
        bytes data;
    }

    function mint(TransferParam[] memory mints) external;

    function transfer(TransferParam[] memory transfers) external;

    /// @notice Domain transaction shape (Paladin), named as Noto's equivalent; it submits the on-chain
    ///         ILockableCapability.createLock entrypoint.
    ///         The lock is created by, and over the tokens of, the transaction sender.
    /// @param recipients intended recipients for the tokens when the lock is spent. Used to construct the spendCommitment. The cancelCommitment is constructed to refund the tokens back to the sender.
    ///                   Each recipient's data is shared privately with that recipient when the lock is spent.
    /// @param data application-specific data for the create operation, shared privately with the sender and the recipients.
    function createTransferLock(
        TransferParam[] calldata recipients,
        bytes calldata data
    ) external;

    /// @notice Domain transaction shape (Paladin); not the on-chain ILockableCapability.spendLock entrypoint.
    /// @param lockId the unique identifier for the lock. This is used to retrieve the lock info from the local state storage.
    /// @param data application-specific data for the spend operation, shared privately with the sender and the recipients.
    function spendLock(
        bytes32 lockId,
        bytes calldata data
    ) external;

    /// @notice Domain transaction shape (Paladin); not the on-chain ILockableCapability.cancelLock entrypoint.
    /// @param lockId the unique identifier for the lock.
    /// @param data application-specific data for the cancel operation, shared privately with the sender and the lock owner.
    function cancelLock(
        bytes32 lockId,
        bytes calldata data
    ) external;

    function deposit(uint256 amount) external;

    function withdraw(uint256 amount) external;

    function setERC20(address erc20) external;

    function balanceOf(
        string memory account
    )
        external
        view
        returns (uint256 totalStates, uint256 totalBalance, bool overflow);
}
