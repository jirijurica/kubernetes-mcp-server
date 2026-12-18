package config

import (
	"testing"

	"github.com/stretchr/testify/suite"
)

type AllowedNamespacesSuite struct {
	suite.Suite
}

func (s *AllowedNamespacesSuite) TestIsNamespaceAllowed() {
	cases := []struct {
		name      string
		namespace string
		patterns  []string
		want      bool
	}{
		{name: "no patterns allows every namespace", namespace: "kube-system", want: true},
		{name: "no patterns allows the empty namespace", namespace: "", want: true},
		{name: "exact match", namespace: "team-a", patterns: []string{"team-a"}, want: true},
		{name: "exact mismatch", namespace: "team-b", patterns: []string{"team-a"}},
		{name: "glob star match", namespace: "team-b", patterns: []string{"team-*"}, want: true},
		{name: "glob star does not match a different prefix", namespace: "dev-team", patterns: []string{"team-*"}},
		{name: "glob question mark match", namespace: "ns-1", patterns: []string{"ns-?"}, want: true},
		{name: "character class match", namespace: "ns-2", patterns: []string{"ns-[12]"}, want: true},
		{name: "character class mismatch", namespace: "ns-3", patterns: []string{"ns-[12]"}},
		{name: "any of several patterns", namespace: "default", patterns: []string{"team-*", "default"}, want: true},
		{name: "empty namespace is never allowed under a restriction", namespace: "", patterns: []string{"*"}},
		{name: "invalid pattern matches nothing", namespace: "x", patterns: []string{"["}},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.Equal(tc.want, IsNamespaceAllowed(tc.namespace, tc.patterns))
		})
	}
}

func (s *AllowedNamespacesSuite) TestFilterAllowedNamespaces() {
	s.Run("keeps matching namespaces in order", func() {
		s.Equal([]string{"ns-2", "ns-1"}, FilterAllowedNamespaces([]string{"ns-2", "other", "ns-1"}, []string{"ns-*"}))
	})
	s.Run("returns input unchanged without patterns", func() {
		s.Equal([]string{"a", "b"}, FilterAllowedNamespaces([]string{"a", "b"}, nil))
	})
}

func (s *AllowedNamespacesSuite) TestLiteralAllowedNamespace() {
	s.Run("single literal pattern", func() {
		ns, ok := LiteralAllowedNamespace([]string{"team-a"})
		s.True(ok)
		s.Equal("team-a", ns)
	})
	s.Run("single glob pattern is not literal", func() {
		_, ok := LiteralAllowedNamespace([]string{"team-*"})
		s.False(ok)
	})
	s.Run("several patterns are not literal", func() {
		_, ok := LiteralAllowedNamespace([]string{"a", "b"})
		s.False(ok)
	})
	s.Run("no patterns", func() {
		_, ok := LiteralAllowedNamespace(nil)
		s.False(ok)
	})
}

func (s *AllowedNamespacesSuite) TestTomlParsing() {
	s.Run("defaults to no restriction", func() {
		cfg, err := ReadToml(s.T().Context(), nil, WithBaseDefault())
		s.Require().NoError(err)
		s.Empty(cfg.AllowedNamespaces.Get())
	})
	s.Run("parses patterns", func() {
		cfg, err := ReadToml(s.T().Context(), []byte(`allowed_namespaces = ["default", "team-*"]`), WithBaseDefault())
		s.Require().NoError(err)
		s.Equal([]string{"default", "team-*"}, cfg.AllowedNamespaces.Get())
		s.NoError(cfg.Validate(s.T().Context()))
	})
	s.Run("rejects a malformed glob", func() {
		cfg, err := ReadToml(s.T().Context(), []byte(`allowed_namespaces = ["team-["]`), WithBaseDefault())
		s.Require().NoError(err)
		err = cfg.Validate(s.T().Context())
		s.Require().Error(err)
		s.Contains(err.Error(), "allowed_namespaces[0]")
	})
	s.Run("rejects an empty pattern", func() {
		cfg, err := ReadToml(s.T().Context(), []byte(`allowed_namespaces = ["default", " "]`), WithBaseDefault())
		s.Require().NoError(err)
		err = cfg.Validate(s.T().Context())
		s.Require().Error(err)
		s.Contains(err.Error(), "allowed_namespaces[1]: pattern must not be empty")
	})
	s.Run("is reloadable", func() {
		prev, err := ReadToml(s.T().Context(), []byte(`allowed_namespaces = ["a"]`))
		s.Require().NoError(err)
		next, err := ReadToml(s.T().Context(), []byte(`allowed_namespaces = ["a", "b"]`), WithPrevious(prev))
		s.Require().NoError(err)
		s.Equal([]string{"a", "b"}, next.AllowedNamespaces.Get())
	})
}

func TestAllowedNamespaces(t *testing.T) {
	suite.Run(t, new(AllowedNamespacesSuite))
}
