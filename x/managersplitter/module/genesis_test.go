package managersplitter_test

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"

	"github.com/bitbadges/bitbadgeschain/app"
	managersplitter "github.com/bitbadges/bitbadgeschain/x/managersplitter/module"
	"github.com/bitbadges/bitbadgeschain/x/managersplitter/types"
)

func TestInitGenesisNilNextManagerSplitterIdDefaultsToOne(t *testing.T) {
	testApp := app.Setup(false)
	ctx := testApp.NewContext(false)

	// Zero-value GenesisState leaves NextManagerSplitterId with a nil big.Int.
	require.NotPanics(t, func() {
		managersplitter.InitGenesis(ctx, testApp.ManagerSplitterKeeper, types.GenesisState{})
	})
	require.Equal(t, sdkmath.OneUint(), testApp.ManagerSplitterKeeper.GetNextManagerSplitterId(ctx))
}
