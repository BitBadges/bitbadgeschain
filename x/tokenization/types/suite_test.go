package types_test

import (
	"testing"

	"github.com/bitbadges/bitbadgeschain/app/params"

	"github.com/stretchr/testify/suite"
)

func init() {
	params.InitSDKConfigWithoutSeal()
}

type TestSuite struct {
	suite.Suite
}

func (suite *TestSuite) SetupSuite() {
	params.InitSDKConfigWithoutSeal()
}

func TestTokenizationTypesTestSuite(t *testing.T) {
	suite.Run(t, new(TestSuite))
}
