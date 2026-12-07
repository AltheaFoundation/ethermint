package types_test

import (
	"testing"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	"github.com/stretchr/testify/require"

	"github.com/evmos/ethermint/x/evm/types"
)

func TestQueryTraceUnpackInterfacesNilSafety(t *testing.T) {
	registry := codectypes.NewInterfaceRegistry()
	types.RegisterInterfaces(registry)

	require.NotPanics(t, func() {
		req := types.QueryTraceTxRequest{
			Msg:          nil,
			Predecessors: []*types.MsgEthereumTx{nil, {}},
		}
		require.NoError(t, req.UnpackInterfaces(registry))
	})

	require.NotPanics(t, func() {
		req := types.QueryTraceBlockRequest{
			Txs: []*types.MsgEthereumTx{nil, {}},
		}
		require.NoError(t, req.UnpackInterfaces(registry))
	})
}
