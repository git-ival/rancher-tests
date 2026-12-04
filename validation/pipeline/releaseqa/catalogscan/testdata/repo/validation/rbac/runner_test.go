//go:build validation && !2.11

package rbac

import (
	"testing"

	"example.com/fixture/actions/projects"
	"github.com/stretchr/testify/suite"
)

type RBACSuite struct {
	suite.Suite
}

func TestRBACSuite(t *testing.T) {
	suite.Run(t, new(RBACSuite))
}

func TestRBACSuiteAgain(t *testing.T) {
	s := &RBACSuite{}
	suite.Run(t, s)
}

func TestPlain(t *testing.T) {
	_ = projects.Name
	t.Run("Sub_Case", func(t *testing.T) {})
}

func TestMain(m *testing.M) {}

func Testlower(t *testing.T) {}
