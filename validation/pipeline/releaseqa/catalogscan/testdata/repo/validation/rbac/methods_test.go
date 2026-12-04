//go:build validation

package rbac

import "github.com/rancher/tests/actions/rbac"

func (s *RBACSuite) TestCreateRole() {
	_ = rbac.Role
}

func (s *RBACSuite) helper() {}

func (s *RBACSuite) TestWithArg(x int) {}
