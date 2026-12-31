package sendmanager_test

import (
	"testing"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	sendmanager "github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile"
	"github.com/bitbadges/bitbadgeschain/x/sendmanager/precompile/test/helpers"
)

type ValidationTestSuite struct {
	suite.Suite
	Precompile *sendmanager.Precompile
	TestSuite  *helpers.TestSuite
}

func TestValidationTestSuite(t *testing.T) {
	suite.Run(t, new(ValidationTestSuite))
}

func (suite *ValidationTestSuite) SetupTest() {
	suite.TestSuite = helpers.NewTestSuite(suite.T())
	suite.Precompile = suite.TestSuite.Precompile
}

func (suite *ValidationTestSuite) TestSend_InvalidJSON() {
	caller := suite.TestSuite.AliceEVM

	method := suite.Precompile.ABI.Methods["send"]
	require.NotNil(suite.T(), method)

	// Invalid JSON
	invalidJSON := `{"fromAddress": "invalid", "toAddress": "invalid"` // Missing closing brace

	input, err := helpers.PackMethodCall(&method, invalidJSON)
	suite.NoError(err) // Packing should succeed

	contract := suite.TestSuite.CreateMockContract(caller, input)
	result, err := suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
	suite.Error(err)
	suite.Nil(result)
	suite.Contains(err.Error(), "JSON")
}

func (suite *ValidationTestSuite) TestSend_MissingFields() {
	caller := suite.TestSuite.AliceEVM

	method := suite.Precompile.ABI.Methods["send"]
	require.NotNil(suite.T(), method)

	// Missing required fields
	msg := map[string]interface{}{
		"fromAddress": suite.TestSuite.Alice.String(),
		// Missing toAddress, amount, denom
	}
	jsonMsg, err := helpers.BuildQueryJSON(msg)
	suite.NoError(err)

	input, err := helpers.PackMethodCall(&method, jsonMsg)
	suite.NoError(err)

	contract := suite.TestSuite.CreateMockContract(caller, input)
	result, err := suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
	suite.Error(err)
	suite.Nil(result)
}

func (suite *ValidationTestSuite) TestSend_EmptyStringFields() {
	caller := suite.TestSuite.AliceEVM

	method := suite.Precompile.ABI.Methods["send"]
	require.NotNil(suite.T(), method)

	jsonMsg, err := helpers.BuildSendJSON(
		"", // Empty from address (will be overridden by caller anyway)
		"", // Empty to address
		"", // Empty amount
		"", // Empty denom
	)
	suite.NoError(err)

	input, err := helpers.PackMethodCall(&method, jsonMsg)
	suite.NoError(err)

	contract := suite.TestSuite.CreateMockContract(caller, input)
	result, err := suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
	suite.Error(err)
	suite.Nil(result)
}

func (suite *ValidationTestSuite) TestSend_InvalidAmountFormat() {
	caller := suite.TestSuite.AliceEVM
	toAddress := suite.TestSuite.Bob.String()

	method := suite.Precompile.ABI.Methods["send"]
	require.NotNil(suite.T(), method)

	// Invalid amount (not a number)
	msg := map[string]interface{}{
		"fromAddress": suite.TestSuite.Alice.String(),
		"toAddress":   toAddress,
		"amount":      "not-a-number",
		"denom":       "stake",
	}
	jsonMsg, err := helpers.BuildQueryJSON(msg)
	suite.NoError(err)

	input, err := helpers.PackMethodCall(&method, jsonMsg)
	suite.NoError(err)

	contract := suite.TestSuite.CreateMockContract(caller, input)
	result, err := suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
	suite.Error(err)
	suite.Nil(result)
}

func (suite *ValidationTestSuite) TestSend_NegativeAmount() {
	caller := suite.TestSuite.AliceEVM
	toAddress := suite.TestSuite.Bob.String()

	method := suite.Precompile.ABI.Methods["send"]
	require.NotNil(suite.T(), method)

	jsonMsg, err := helpers.BuildSendJSON(
		suite.TestSuite.Alice.String(),
		toAddress,
		"-1000", // Negative amount
		"stake",
	)
	suite.NoError(err)

	input, err := helpers.PackMethodCall(&method, jsonMsg)
	suite.NoError(err)

	contract := suite.TestSuite.CreateMockContract(caller, input)
	result, err := suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
	suite.Error(err)
	suite.Nil(result)
}

func (suite *ValidationTestSuite) TestSend_ZeroToAddressRejected() {
	caller := suite.TestSuite.AliceEVM

	method := suite.Precompile.ABI.Methods["send"]
	require.NotNil(suite.T(), method)

	zeroBech32 := sdk.AccAddress(common.Address{}.Bytes()).String()
	zeroRecipients := []string{
		"0x0000000000000000000000000000000000000000",
		"0X0000000000000000000000000000000000000000",
		"0000000000000000000000000000000000000000",
		zeroBech32,
	}

	for _, toAddr := range zeroRecipients {
		suite.Run(toAddr, func() {
			jsonMsg, err := helpers.BuildSendJSON(
				suite.TestSuite.Alice.String(),
				toAddr,
				"1000",
				"stake",
			)
			suite.Require().NoError(err)

			input, err := helpers.PackMethodCall(&method, jsonMsg)
			suite.Require().NoError(err)

			contract := suite.TestSuite.CreateMockContract(caller, input)
			result, err := suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
			suite.Require().Error(err, "zero to_address %q must be rejected", toAddr)
			suite.Nil(result)
			suite.Contains(err.Error(), "zero address")
		})
	}

	// Positive control: leading-zero non-zero address (0x...0001) must not be rejected as a zero address.
	suite.Run("leading_zero_non_zero_address_allowed_by_validation", func() {
		jsonMsg, err := helpers.BuildSendJSON(
			suite.TestSuite.Alice.String(),
			"0x0000000000000000000000000000000000000001",
			"1000",
			"stake",
		)
		suite.Require().NoError(err)

		input, err := helpers.PackMethodCall(&method, jsonMsg)
		suite.Require().NoError(err)

		contract := suite.TestSuite.CreateMockContract(caller, input)
		_, err = suite.Precompile.Execute(suite.TestSuite.Ctx, contract, false)
		if err != nil {
			suite.NotContains(err.Error(), "zero address", "0x...0001 must not fail zero-address validation")
			if precompileErr, ok := err.(*sendmanager.PrecompileError); ok {
				suite.NotEqual(sendmanager.ErrorCodeInvalidInput, precompileErr.Code, "0x...0001 must pass input validation")
			}
		}
	})
}

