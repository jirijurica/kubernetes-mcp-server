package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/stretchr/testify/suite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type FanOutListSuite struct {
	suite.Suite
}

// fakeNamespaces serves items per namespace with server-side paging, where
// the continue token is the offset of the next item.
type fakeNamespaces struct {
	items map[string][]string
	got   []string
}

func (f *fakeNamespaces) list(_ context.Context, ns string, o metav1.ListOptions) (int, string, error) {
	all := f.items[ns]
	start := 0
	if o.Continue != "" {
		var err error
		if start, err = strconv.Atoi(o.Continue); err != nil {
			return 0, "", err
		}
	}
	end := len(all)
	if o.Limit > 0 && start+int(o.Limit) < end {
		end = start + int(o.Limit)
	}
	f.got = append(f.got, all[start:end]...)
	next := ""
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	return end - start, next, nil
}

func (s *FanOutListSuite) newFake() *fakeNamespaces {
	return &fakeNamespaces{items: map[string][]string{
		"a": {"a1", "a2", "a3"},
		"b": {},
		"c": {"c1", "c2"},
	}}
}

func (s *FanOutListSuite) TestContinueToken() {
	s.Run("round trips index and inner token", func() {
		idx, inner, err := DecodeFanOutContinue(EncodeFanOutContinue(3, "abc"))
		s.Require().NoError(err)
		s.Equal(3, idx)
		s.Equal("abc", inner)
	})
	s.Run("empty token starts at the beginning", func() {
		idx, inner, err := DecodeFanOutContinue("")
		s.Require().NoError(err)
		s.Equal(0, idx)
		s.Empty(inner)
	})
	s.Run("rejects a token from a single-namespace list", func() {
		_, _, err := DecodeFanOutContinue("eyJ2IjoibWV0YS5rOHMuaW8vdjEi")
		s.Error(err)
	})
	s.Run("rejects a corrupted token", func() {
		_, _, err := DecodeFanOutContinue(fanOutContinuePrefix + "!!!")
		s.Error(err)
	})
}

func (s *FanOutListSuite) TestFanOutList() {
	namespaces := []string{"a", "b", "c"}

	s.Run("without a limit returns every item in namespace order", func() {
		f := s.newFake()
		next, err := FanOutList(s.T().Context(), namespaces, metav1.ListOptions{}, f.list)
		s.Require().NoError(err)
		s.Empty(next)
		s.Equal([]string{"a1", "a2", "a3", "c1", "c2"}, f.got)
	})

	s.Run("pages with a limit spanning namespaces", func() {
		f := s.newFake()
		var pages [][]string
		opts := metav1.ListOptions{Limit: 2}
		for i := 0; i < 10; i++ {
			f.got = nil
			next, err := FanOutList(s.T().Context(), namespaces, opts, f.list)
			s.Require().NoError(err)
			pages = append(pages, f.got)
			if next == "" {
				break
			}
			opts.Continue = next
		}
		s.Equal([][]string{{"a1", "a2"}, {"a3", "c1"}, {"c2"}}, pages)
	})

	s.Run("limit that ends exactly at the last namespace returns no token", func() {
		f := s.newFake()
		next, err := FanOutList(s.T().Context(), []string{"c"}, metav1.ListOptions{Limit: 2}, f.list)
		s.Require().NoError(err)
		s.Empty(next)
	})

	s.Run("keeps reading a namespace when the server stops early", func() {
		calls := 0
		next, err := FanOutList(s.T().Context(), []string{"x"}, metav1.ListOptions{Limit: 4}, func(_ context.Context, _ string, o metav1.ListOptions) (int, string, error) {
			calls++
			if o.Continue == "" {
				return 1, "more", nil
			}
			return 3, "", nil
		})
		s.Require().NoError(err)
		s.Empty(next)
		s.Equal(2, calls)
	})

	s.Run("wraps a namespace error with its name", func() {
		_, err := FanOutList(s.T().Context(), []string{"bad"}, metav1.ListOptions{}, func(context.Context, string, metav1.ListOptions) (int, string, error) {
			return 0, "", errors.New("boom")
		})
		s.Require().Error(err)
		s.Equal(`namespace "bad": boom`, err.Error())
	})

	s.Run("rejects an invalid continue token", func() {
		_, err := FanOutList(s.T().Context(), namespaces, metav1.ListOptions{Continue: "nope"}, s.newFake().list)
		s.Error(err)
	})

	s.Run("no namespaces returns nothing", func() {
		f := s.newFake()
		next, err := FanOutList(s.T().Context(), nil, metav1.ListOptions{Limit: 5}, f.list)
		s.Require().NoError(err)
		s.Empty(next)
		s.Empty(f.got, fmt.Sprintf("got %v", f.got))
	})
}

func TestFanOutList(t *testing.T) {
	suite.Run(t, new(FanOutListSuite))
}
