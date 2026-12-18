package kubernetes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// HelmStorageExemptionSuite checks that Helm's marked release storage
// requests may reach Helm release Secrets despite denied_resources, and
// nothing else.
type HelmStorageExemptionSuite struct {
	suite.Suite
	mockServer      *test.MockServer
	cfg             *config.Config
	rt              *AccessControlRoundTripper
	delegateCalled  bool
	forwardedHeader string
}

func (s *HelmStorageExemptionSuite) SetupTest() {
	s.mockServer = test.NewMockServer()
	handler := test.NewDiscoveryClientHandler()
	handler.APIResourceLists[0].APIResources = append(handler.APIResourceLists[0].APIResources,
		metav1.APIResource{Name: "secrets", Kind: "Secret", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "update", "delete"}},
		metav1.APIResource{Name: "configmaps", Kind: "ConfigMap", Namespaced: true, Verbs: metav1.Verbs{"get", "list", "create", "update", "delete"}},
	)
	s.mockServer.Handle(handler)
	clientSet, err := kubernetes.NewForConfig(s.mockServer.Config())
	s.Require().NoError(err)
	restMapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(clientSet.Discovery()))

	s.cfg = config.New()
	s.cfg.DeniedResources.SetForTest([]config.GroupVersionKind{
		{Version: "v1", Kind: "Secret"},
		{Version: "v1", Kind: "ConfigMap"},
	})
	s.rt = NewAccessControlRoundTripper(s.T().Context(), AccessControlRoundTripperConfig{
		Delegate: &mockRoundTripper{
			called: &s.delegateCalled,
			onRequest: func(w http.ResponseWriter, r *http.Request) {
				s.forwardedHeader = r.Header.Get(helmStorageHeader)
				w.WriteHeader(http.StatusOK)
			},
		},
		RestMapperProvider: func() meta.RESTMapper { return restMapper },
		ConfigProvider:     func() *config.Config { return s.cfg },
	})
}

func (s *HelmStorageExemptionSuite) TearDownTest() {
	s.mockServer.Close()
}

func (s *HelmStorageExemptionSuite) roundTrip(marked bool, method, path, body string) error {
	s.delegateCalled = false
	s.forwardedHeader = ""
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	if marked {
		req.Header.Set(helmStorageHeader, "true")
	}
	resp, err := s.rt.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	return err
}

func (s *HelmStorageExemptionSuite) TestMarkedHelmReleaseRequestsPass() {
	cases := []struct{ name, method, path, body string }{
		{"get release Secret", "GET", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.app.v1", ""},
		{"list Secrets by owner=helm", "GET", "/api/v1/namespaces/default/secrets?labelSelector=owner%3Dhelm%2Cname%3Dapp", ""},
		{"list Secrets by owner==helm across namespaces", "GET", "/api/v1/secrets?labelSelector=owner%3D%3Dhelm", ""},
		{"create release Secret", "POST", "/api/v1/namespaces/default/secrets", `{"metadata":{"name":"sh.helm.release.v1.app.v1"}}`},
		{"update release Secret", "PUT", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.app.v1", `{"metadata":{"name":"sh.helm.release.v1.app.v1"}}`},
		{"delete release Secret", "DELETE", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.app.v1", ""},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.Require().NoError(s.roundTrip(true, tc.method, tc.path, tc.body))
			s.True(s.delegateCalled)
			s.Empty(s.forwardedHeader, "the marker must not reach the API server")
		})
	}
}

func (s *HelmStorageExemptionSuite) TestOtherRequestsStayDenied() {
	cases := []struct {
		name, method, path, body string
		marked                   bool
	}{
		{"unmarked get of a release Secret", "GET", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.app.v1", "", false},
		{"unmarked list by owner=helm", "GET", "/api/v1/namespaces/default/secrets?labelSelector=owner%3Dhelm", "", false},
		{"marked get of another Secret", "GET", "/api/v1/namespaces/default/secrets/db-password", "", true},
		{"marked list without a selector", "GET", "/api/v1/namespaces/default/secrets", "", true},
		{"marked list with another owner", "GET", "/api/v1/namespaces/default/secrets?labelSelector=owner%3Dme", "", true},
		{"marked list with owner!=helm", "GET", "/api/v1/namespaces/default/secrets?labelSelector=owner%21%3Dhelm", "", true},
		{"marked list with owner in (helm,x)", "GET", "/api/v1/namespaces/default/secrets?labelSelector=owner+in+%28helm%2Cx%29", "", true},
		{"marked create of another Secret", "POST", "/api/v1/namespaces/default/secrets", `{"metadata":{"name":"evil"}}`, true},
		{"marked create with an unreadable body", "POST", "/api/v1/namespaces/default/secrets", "not-json", true},
		{"marked release-named ConfigMap", "GET", "/api/v1/namespaces/default/configmaps/sh.helm.release.v1.app.v1", "", true},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			err := s.roundTrip(tc.marked, tc.method, tc.path, tc.body)
			s.Require().Error(err)
			s.Contains(err.Error(), "resource not allowed")
			s.False(s.delegateCalled)
		})
	}
}

func (s *HelmStorageExemptionSuite) TestOtherChecksStillApply() {
	s.Run("allowed_namespaces still applies to marked requests", func() {
		s.cfg.AllowedNamespaces.SetForTest([]string{"team-*"})
		err := s.roundTrip(true, "GET", "/api/v1/namespaces/default/secrets/sh.helm.release.v1.app.v1", "")
		s.Require().Error(err)
		s.Contains(err.Error(), `namespace "default" is not allowed`)
	})
	s.Run("the marker is stripped from requests that are not denied", func() {
		s.cfg.DeniedResources.SetForTest(nil)
		s.cfg.AllowedNamespaces.SetForTest(nil)
		s.Require().NoError(s.roundTrip(true, "GET", "/api/v1/namespaces/default/configmaps/x", ""))
		s.Empty(s.forwardedHeader)
	})
}

func (s *HelmStorageExemptionSuite) TestHelmStorageClientsetMarksRequests() {
	var seen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get(helmStorageHeader)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"SecretList","apiVersion":"v1","items":[]}`))
	}))
	defer server.Close()
	clientset, err := NewHelmStorageClientset(&rest.Config{Host: server.URL})
	s.Require().NoError(err)
	_, err = clientset.CoreV1().Secrets("default").List(s.T().Context(), metav1.ListOptions{LabelSelector: "owner=helm"})
	s.Require().NoError(err)
	s.Equal("true", seen)
}

func TestHelmStorageExemption(t *testing.T) {
	suite.Run(t, new(HelmStorageExemptionSuite))
}
