package test_helpers

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

func TestCfmmCommonTestSuite(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(CfmmCommonTestSuite))
}
