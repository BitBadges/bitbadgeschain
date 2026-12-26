package app

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	codectypes "github.com/cosmos/cosmos-sdk/codec/types"
	authtypes "github.com/cosmos/cosmos-sdk/x/auth/types"
	govkeeper "github.com/cosmos/cosmos-sdk/x/gov/keeper"
	govtypes "github.com/cosmos/cosmos-sdk/x/gov/types"
	govv1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1"
	govv1beta1 "github.com/cosmos/cosmos-sdk/x/gov/types/v1beta1"
)

// TestLegacyGovRouterKeepsBaseGovRoute pins the gov legacy-content router
// wiring after x/params removal in Cosmos SDK v0.55.
func TestLegacyGovRouterKeepsBaseGovRoute(t *testing.T) {
	app := Setup(false)
	router := app.GovKeeper.LegacyRouter()

	require.True(t, router.HasRoute(govtypes.RouterKey),
		"legacy gov router must keep the base gov route")
	require.False(t, router.HasRoute("params"),
		"legacy gov router must not register a params execution handler")
}

// TestLegacyParameterChangeProposalDecodeAndExport verifies that historical
// ParameterChangeProposal entries decode cleanly for queries and genesis export
// while keeping the params legacy gov route unregistered.
func TestLegacyParameterChangeProposalDecodeAndExport(t *testing.T) {
	testApp := Setup(false)
	ctx := testApp.NewContext(false)

	require.False(t, testApp.GovKeeper.LegacyRouter().HasRoute("params"))
	require.True(t, testApp.GovKeeper.LegacyRouter().HasRoute(govtypes.RouterKey))

	legacyProp := &LegacyParameterChangeProposal{
		Title:       "Historical param update",
		Description: "Stored before x/params removal",
		Changes: []*LegacyParamChange{
			{
				Subspace: "staking",
				Key:      "MaxValidators",
				Value:    "100",
			},
		},
	}

	contentAny, err := codectypes.NewAnyWithValue(legacyProp)
	require.NoError(t, err)
	require.Equal(t, "/cosmos.params.v1beta1.ParameterChangeProposal", contentAny.TypeUrl)

	// Verify decode via InterfaceRegistry.UnpackAny.
	var decodedContent govv1beta1.Content
	require.NoError(t, testApp.InterfaceRegistry().UnpackAny(contentAny, &decodedContent))
	decodedProp, ok := decodedContent.(*LegacyParameterChangeProposal)
	require.True(t, ok)
	require.Equal(t, legacyProp.Title, decodedProp.Title)
	require.Equal(t, legacyProp.Description, decodedProp.Description)
	require.Len(t, decodedProp.Changes, 1)
	require.Equal(t, "staking", decodedProp.Changes[0].Subspace)
	require.Equal(t, "MaxValidators", decodedProp.Changes[0].Key)
	require.Equal(t, "100", decodedProp.Changes[0].Value)

	// Persist a historical v1 proposal wrapping MsgExecLegacyContent with the legacy proposal.
	legacyMsg := &govv1.MsgExecLegacyContent{
		Content:   contentAny,
		Authority: authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	}
	msgAny, err := codectypes.NewAnyWithValue(legacyMsg)
	require.NoError(t, err)

	submitTime := time.Unix(1_700_000_000, 0).UTC()
	proposal := govv1.Proposal{
		Id:              1,
		Messages:        []*codectypes.Any{msgAny},
		Status:          govv1.StatusPassed,
		SubmitTime:      &submitTime,
		DepositEndTime:  &submitTime,
		VotingStartTime: &submitTime,
		VotingEndTime:   &submitTime,
		Title:           legacyProp.Title,
		Summary:         legacyProp.Description,
		Proposer:        authtypes.NewModuleAddress(govtypes.ModuleName).String(),
	}
	require.NoError(t, testApp.GovKeeper.Proposals.Set(ctx, proposal.Id, proposal))

	// Querying the stored proposal must succeed.
	queryServer := govkeeper.NewQueryServer(testApp.GovKeeper)
	resp, err := queryServer.Proposal(ctx, &govv1.QueryProposalRequest{ProposalId: proposal.Id})
	require.NoError(t, err)
	require.NotNil(t, resp.Proposal)
	require.Len(t, resp.Proposal.Messages, 1)

	// Exporting gov genesis must succeed without panic and JSON-encode cleanly.
	var exportedJSON []byte
	require.NotPanics(t, func() {
		exported, exportErr := testApp.ModuleManager.ExportGenesisForModules(ctx, testApp.AppCodec(), []string{govtypes.ModuleName})
		require.NoError(t, exportErr)
		exportedJSON = exported[govtypes.ModuleName]
	})
	require.Contains(t, string(exportedJSON), "/cosmos.params.v1beta1.ParameterChangeProposal")
	require.Contains(t, string(exportedJSON), "MaxValidators")
}
