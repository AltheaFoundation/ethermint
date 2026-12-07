package keeper_test

import (
	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	sdk "github.com/cosmos/cosmos-sdk/types"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	authtx "github.com/cosmos/cosmos-sdk/x/auth/tx"
	"github.com/ethereum/go-ethereum/common"
	abci "github.com/tendermint/tendermint/abci/types"
	"math/big"

	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"

	ethtypes "github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/params"
	"github.com/evmos/ethermint/x/evm/statedb"
	"github.com/evmos/ethermint/x/evm/types"
)

func (suite *KeeperTestSuite) TestEthereumTx() {
	var (
		err             error
		msg             *types.MsgEthereumTx
		signer          ethtypes.Signer
		vmdb            *statedb.StateDB
		chainCfg        *params.ChainConfig
		expectedGasUsed uint64
	)

	testCases := []struct {
		name     string
		malleate func()
		expErr   bool
	}{
		{
			"Deploy contract tx - insufficient gas",
			func() {
				msg, err = suite.createContractMsgTx(
					vmdb.GetNonce(suite.address),
					signer,
					chainCfg,
					big.NewInt(1),
				)
				suite.Require().NoError(err)
			},
			true,
		},
		{
			"Transfer funds tx",
			func() {
				msg, _, err = newEthMsgTx(
					vmdb.GetNonce(suite.address),
					suite.ctx.BlockHeight(),
					suite.address,
					chainCfg,
					suite.signer,
					signer,
					ethtypes.AccessListTxType,
					nil,
					nil,
				)
				suite.Require().NoError(err)
				expectedGasUsed = params.TxGas
			},
			false,
		},
	}

	for _, tc := range testCases {
		suite.Run(tc.name, func() {
			suite.SetupTest()
			keeperParams := suite.app.EvmKeeper.GetParams(suite.ctx)
			chainCfg = keeperParams.ChainConfig.EthereumConfig(suite.app.EvmKeeper.ChainID())
			signer = ethtypes.LatestSignerForChainID(suite.app.EvmKeeper.ChainID())
			vmdb = suite.StateDB()

			tc.malleate()
			suite.app.EvmKeeper.SetAnteVerifiedSender(suite.ctx, msg.AsTransaction().Hash(), suite.address)
			res, err := suite.app.EvmKeeper.EthereumTx(suite.ctx, msg)
			if tc.expErr {
				suite.Require().Error(err)
				return
			}
			suite.Require().NoError(err)
			suite.Require().Equal(expectedGasUsed, res.GasUsed)
			suite.Require().False(res.Failed())
		})
	}
}

func (suite *KeeperTestSuite) TestUpdateParams() {
	testCases := []struct {
		name      string
		request   *types.MsgUpdateParams
		expectErr bool
	}{
		{
			name:      "fail - invalid authority",
			request:   &types.MsgUpdateParams{Authority: "foobar"},
			expectErr: true,
		},
		{
			name: "pass - valid Update msg",
			request: &types.MsgUpdateParams{
				Authority: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
				Params:    types.DefaultParams(),
			},
			expectErr: false,
		},
	}

	for _, tc := range testCases {
		tc := tc
		suite.Run("MsgUpdateParams", func() {
			_, err := suite.app.EvmKeeper.UpdateParams(suite.ctx, tc.request)
			if tc.expectErr {
				suite.Require().Error(err)
			} else {
				suite.Require().NoError(err)
			}
		})
	}
}

func (suite *KeeperTestSuite) TestEthereumTxRequiresAnteReceipt() {
	k := suite.app.EvmKeeper
	recipient := common.Address{0x10}
	msg := types.NewTx(k.ChainID(), 0, &recipient, big.NewInt(1), params.TxGas, big.NewInt(1), nil, nil, nil, nil)
	msg.From = suite.address.Hex()
	suite.Require().NoError(msg.Sign(suite.ethSigner, suite.signer))
	ctx := suite.ctx.WithTxBytes([]byte("ordinary signed transfer"))
	coins := sdk.NewCoins(sdk.NewInt64Coin(suite.denom, 100))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(ctx, types.ModuleName, coins))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToModule(ctx, types.ModuleName, types.FeeBurner, coins))
	before := suite.app.BankKeeper.GetAllBalances(ctx, types.FeeBurnerAccount)
	suite.Require().False(before.Empty())
	_, err := k.EthereumTx(ctx, msg)
	suite.Require().ErrorIs(err, sdkerrors.ErrUnauthorized)
	suite.Require().ErrorContains(err, "EVM ante sender receipt")
	suite.Require().Equal(before, suite.app.BankKeeper.GetAllBalances(ctx, types.FeeBurnerAccount))
}

func (suite *KeeperTestSuite) TestAnteReceiptScopeAndSingleUse() {
	k := suite.app.EvmKeeper
	ctx := suite.ctx.WithTxBytes([]byte("first envelope"))
	other := suite.ctx.WithTxBytes([]byte("second envelope"))
	first, second := common.Hash{1}, common.Hash{2}
	k.SetAnteVerifiedSender(ctx, first, suite.address)
	k.SetAnteVerifiedSender(ctx, second, suite.address)
	_, exists := k.ConsumeAnteVerifiedSender(other, first)
	suite.Require().False(exists)
	for _, hash := range []common.Hash{first, second} {
		sender, exists := k.ConsumeAnteVerifiedSender(ctx, hash)
		suite.Require().True(exists)
		suite.Require().Equal(suite.address, sender)
		_, exists = k.ConsumeAnteVerifiedSender(ctx, hash)
		suite.Require().False(exists)
	}
}

func (suite *KeeperTestSuite) TestDeliverEthereumBatchConsumesEachReceipt() {
	k := suite.app.EvmKeeper
	// Start a block with a firmly committed, funded sender account.
	amount := sdk.NewCoins(sdk.NewInt64Coin(suite.denom, 1_000_000))
	suite.Require().NoError(suite.app.BankKeeper.MintCoins(suite.ctx, types.ModuleName, amount))
	suite.Require().NoError(suite.app.BankKeeper.SendCoinsFromModuleToAccount(suite.ctx, types.ModuleName, suite.address.Bytes(), amount))
	suite.Commit()
	recipient := common.Address{0x10}
	start := k.GetNonce(suite.ctx, suite.address)
	buildBatch := func(nonces ...uint64) ([]sdk.Msg, []byte) {
		msgs := make([]sdk.Msg, 0, len(nonces))
		for _, nonce := range nonces {
			msg := types.NewTx(k.ChainID(), nonce, &recipient, big.NewInt(1), params.TxGas, big.NewInt(1), nil, nil, nil, nil)
			msg.From = suite.address.Hex()
			suite.Require().NoError(msg.Sign(suite.ethSigner, suite.signer))
			msg.From = ""
			msgs = append(msgs, msg)
		}
		builder := suite.clientCtx.TxConfig.NewTxBuilder().(authtx.ExtensionOptionsTxBuilder)
		option, err := codectypes.NewAnyWithValue(&types.ExtensionOptionsEthereumTx{})
		suite.Require().NoError(err)
		builder.SetExtensionOptions(option)
		builder.SetGasLimit(uint64(len(nonces)) * params.TxGas)
		builder.SetFeeAmount(sdk.NewCoins(sdk.NewInt64Coin(suite.denom, int64(len(nonces))*int64(params.TxGas))))
		suite.Require().NoError(builder.SetMsgs(msgs...))
		bz, err := suite.clientCtx.TxConfig.TxEncoder()(builder.GetTx())
		suite.Require().NoError(err)
		return msgs, bz
	}

	// A failed nonce check happens after fee escrow; neither the escrow nor
	// receipts should survive in the committed state for this envelope.
	burnerBefore := suite.app.BankKeeper.GetAllBalances(suite.ctx, types.FeeBurnerAccount)
	failed, failedBytes := buildBatch(start, start+2)
	invalid := suite.app.DeliverTx(abci.RequestDeliverTx{Tx: failedBytes})
	suite.Require().False(invalid.IsOK())
	suite.Require().Contains(invalid.Log, "nonce")
	suite.Require().Equal(burnerBefore, suite.app.BankKeeper.GetAllBalances(suite.ctx, types.FeeBurnerAccount))
	suite.Require().Equal(start, k.GetNonce(suite.ctx, suite.address))
	for _, raw := range failed {
		_, exists := k.ConsumeAnteVerifiedSender(suite.ctx.WithTxBytes(failedBytes), raw.(*types.MsgEthereumTx).AsTransaction().Hash())
		suite.Require().False(exists)
	}

	msgs, bz := buildBatch(start, start+1)
	res := suite.app.DeliverTx(abci.RequestDeliverTx{Tx: bz})
	suite.Require().True(res.IsOK(), "%s", res.Log)
	suite.Require().Equal(start+2, k.GetNonce(suite.ctx, suite.address))
	suite.Require().Equal(sdk.NewInt(2), suite.app.BankKeeper.GetBalance(suite.ctx, recipient.Bytes(), suite.denom).Amount)
	for _, raw := range msgs {
		_, exists := k.ConsumeAnteVerifiedSender(suite.ctx.WithTxBytes(bz), raw.(*types.MsgEthereumTx).AsTransaction().Hash())
		suite.Require().False(exists)
	}
}
