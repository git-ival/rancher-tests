package other

import (
	"testing"

	testifysuite "github.com/stretchr/testify/suite"
)

type OtherSuite struct {
	testifysuite.Suite
}

func (o OtherSuite) TestA() {}

func TestOtherSuite(t *testing.T) {
	var x OtherSuite
	testifysuite.Run(t, &x)
}
