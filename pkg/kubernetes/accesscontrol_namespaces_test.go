package kubernetes

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/suite"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/restmapper"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// AllowedNamespacesRoundTripperSuite exercises allowed_namespaces enforcement
// in the AccessControlRoundTripper.
type AllowedNamespacesRoundTripperSuite struct {
	suite.Suite
	mockServer      *test.MockServer
	restMapper      *restmapper.DeferredDiscoveryRESTMapper
	discoveryClient discovery.DiscoveryInterface
	cfg             *config.Config
	delegateCalled  bool
	rt              *AccessControlRoundTripper
}

func (s *AllowedNamespacesRoundTripperSuite) SetupTest() {
	s.mockServer = test.NewMockServer()
	handler := test.NewDiscoveryClientHandler(
		metav1.APIResourceList{
			GroupVersion: "rbac.authorization.k8s.io/v1",
			APIResources: []metav1.APIResource{
				{Name: "clusterroles", Kind: "ClusterRole", Namespaced: false, Verbs: metav1.Verbs{"get", "list"}},
				{Name: "roles", Kind: "Role", Namespaced: true, Verbs: metav1.Verbs{"get", "list"}},
			},
		},
		metav1.APIResourceList{
			GroupVersion: "subresources.kubevirt.io/v1",
			APIResources: []metav1.APIResource{
				{Name: "virtualmachineinstances/pause", Namespaced: true},
			},
		},
	)
	handler.APIResourceLists[0].APIResources = append(handler.APIResourceLists[0].APIResources,
		metav1.APIResource{Name: "namespaces", Kind: "Namespace", Namespaced: false, Verbs: metav1.Verbs{"get", "list", "create", "delete"}},
		metav1.APIResource{Name: "pods/exec", Kind: "PodExecOptions", Namespaced: true, Verbs: metav1.Verbs{"create", "get"}},
		metav1.APIResource{Name: "pods/log", Kind: "Pod", Namespaced: true, Verbs: metav1.Verbs{"get"}},
	)
	s.mockServer.Handle(handler)

	clientSet, err := kubernetes.NewForConfig(s.mockServer.Config())
	s.Require().NoError(err)
	s.discoveryClient = clientSet.Discovery()
	s.restMapper = restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(s.discoveryClient))

	s.cfg = config.New()
	s.cfg.AllowedNamespaces.SetForTest([]string{"default", "team-*"})
	s.delegateCalled = false
	s.rt = NewAccessControlRoundTripper(s.T().Context(), AccessControlRoundTripperConfig{
		Delegate: &mockRoundTripper{
			called:    &s.delegateCalled,
			onRequest: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
		},
		RestMapperProvider:   func() meta.RESTMapper { return s.restMapper },
		RawDiscoveryProvider: func() discovery.DiscoveryInterface { return s.discoveryClient },
		ConfigProvider:       func() *config.Config { return s.cfg },
	})
}

func (s *AllowedNamespacesRoundTripperSuite) TearDownTest() {
	s.mockServer.Close()
}

func (s *AllowedNamespacesRoundTripperSuite) roundTrip(method, path, body string) error {
	s.delegateCalled = false
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	resp, err := s.rt.RoundTrip(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	return err
}

func (s *AllowedNamespacesRoundTripperSuite) TestNamespacedRequests() {
	allowed := []struct{ name, method, path string }{
		{"get pod in exact allowed namespace", "GET", "/api/v1/namespaces/default/pods/p"},
		{"list pods in glob-matching namespace", "GET", "/api/v1/namespaces/team-a/pods"},
		{"delete pod in allowed namespace", "DELETE", "/api/v1/namespaces/team-b/pods/p"},
		{"list deployments in allowed namespace", "GET", "/apis/apps/v1/namespaces/default/deployments"},
		{"pod exec subresource in allowed namespace", "POST", "/api/v1/namespaces/default/pods/p/exec"},
		{"pod log subresource in allowed namespace", "GET", "/api/v1/namespaces/default/pods/p/log"},
		{"kubevirt subresource in allowed namespace", "PUT", "/apis/subresources.kubevirt.io/v1/namespaces/team-x/virtualmachineinstances/vm/pause"},
	}
	for _, tc := range allowed {
		s.Run(tc.name+" passes", func() {
			s.NoError(s.roundTrip(tc.method, tc.path, ""))
			s.True(s.delegateCalled)
		})
	}

	denied := []struct{ name, method, path string }{
		{"get pod in other namespace", "GET", "/api/v1/namespaces/kube-system/pods/p"},
		{"create pod in other namespace", "POST", "/api/v1/namespaces/kube-system/pods"},
		{"delete deployment in other namespace", "DELETE", "/apis/apps/v1/namespaces/other/deployments/d"},
		{"pod exec in other namespace", "POST", "/api/v1/namespaces/other/pods/p/exec"},
		{"pod log in other namespace", "GET", "/api/v1/namespaces/other/pods/p/log"},
		{"kubevirt subresource in other namespace", "PUT", "/apis/subresources.kubevirt.io/v1/namespaces/other/virtualmachineinstances/vm/pause"},
		{"prefix of an allowed name", "GET", "/api/v1/namespaces/defaultx/pods"},
	}
	for _, tc := range denied {
		s.Run(tc.name+" is rejected", func() {
			err := s.roundTrip(tc.method, tc.path, "")
			s.Require().Error(err)
			s.Contains(err.Error(), "is not allowed (allowed_namespaces: default, team-*)")
			s.False(s.delegateCalled)
		})
	}
}

func (s *AllowedNamespacesRoundTripperSuite) TestClusterWideRequests() {
	s.Run("cluster-wide list of a namespaced resource is rejected", func() {
		err := s.roundTrip("GET", "/api/v1/pods", "")
		s.Require().Error(err)
		s.Contains(err.Error(), "cluster-wide access to namespaced resource pods is not allowed")
		s.False(s.delegateCalled)
	})
	s.Run("cluster-wide watch of a namespaced resource is rejected", func() {
		s.Error(s.roundTrip("GET", "/apis/apps/v1/deployments?watch=true", ""))
		s.False(s.delegateCalled)
	})
	s.Run("cluster-wide list of namespaced roles is rejected", func() {
		s.Error(s.roundTrip("GET", "/apis/rbac.authorization.k8s.io/v1/roles", ""))
	})
	s.Run("nodes are cluster-scoped and pass", func() {
		s.NoError(s.roundTrip("GET", "/api/v1/nodes", ""))
		s.True(s.delegateCalled)
	})
	s.Run("cluster roles are cluster-scoped and pass", func() {
		s.NoError(s.roundTrip("DELETE", "/apis/rbac.authorization.k8s.io/v1/clusterroles/x", ""))
		s.True(s.delegateCalled)
	})
}

func (s *AllowedNamespacesRoundTripperSuite) TestNamespaceObjects() {
	s.Run("listing namespaces passes", func() {
		s.NoError(s.roundTrip("GET", "/api/v1/namespaces", ""))
		s.True(s.delegateCalled)
	})
	s.Run("getting an allowed namespace passes", func() {
		s.NoError(s.roundTrip("GET", "/api/v1/namespaces/team-a", ""))
		s.True(s.delegateCalled)
	})
	s.Run("getting another namespace is rejected", func() {
		s.Error(s.roundTrip("GET", "/api/v1/namespaces/kube-system", ""))
		s.False(s.delegateCalled)
	})
	s.Run("deleting another namespace is rejected", func() {
		s.Error(s.roundTrip("DELETE", "/api/v1/namespaces/kube-system", ""))
		s.False(s.delegateCalled)
	})
	s.Run("creating an allowed namespace passes", func() {
		s.NoError(s.roundTrip("POST", "/api/v1/namespaces", `{"metadata":{"name":"team-new"}}`))
		s.True(s.delegateCalled)
	})
	s.Run("creating another namespace is rejected", func() {
		s.Error(s.roundTrip("POST", "/api/v1/namespaces", `{"metadata":{"name":"evil"}}`))
		s.False(s.delegateCalled)
	})
	s.Run("creating a namespace without a name is rejected", func() {
		err := s.roundTrip("POST", "/api/v1/namespaces", `{"metadata":{"generateName":"team-"}}`)
		s.Require().Error(err)
		s.Contains(err.Error(), "without an explicit name")
	})
}

func (s *AllowedNamespacesRoundTripperSuite) TestConfiguration() {
	s.Run("no restriction leaves cluster-wide lists untouched", func() {
		s.cfg.AllowedNamespaces.SetForTest(nil)
		s.NoError(s.roundTrip("GET", "/api/v1/pods", ""))
		s.True(s.delegateCalled)
	})
	s.Run("a changed live config applies to the next request", func() {
		s.cfg.AllowedNamespaces.SetForTest([]string{"default"})
		s.Error(s.roundTrip("GET", "/api/v1/namespaces/team-a/pods", ""))
		s.cfg.AllowedNamespaces.SetForTest([]string{"team-*"})
		s.NoError(s.roundTrip("GET", "/api/v1/namespaces/team-a/pods", ""))
	})
	s.Run("snapshot patterns apply without a config provider", func() {
		called := false
		rt := NewAccessControlRoundTripper(s.T().Context(), AccessControlRoundTripperConfig{
			Delegate: &mockRoundTripper{
				called:    &called,
				onRequest: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
			},
			RestMapperProvider: func() meta.RESTMapper { return s.restMapper },
			AllowedNamespaces:  []string{"default"},
		})
		_, err := rt.RoundTrip(httptest.NewRequest("GET", "/api/v1/namespaces/other/pods", nil))
		s.Error(err)
		s.False(called)
	})
	s.Run("API path prefix is stripped before the check", func() {
		called := false
		rt := NewAccessControlRoundTripper(s.T().Context(), AccessControlRoundTripperConfig{
			Delegate: &mockRoundTripper{
				called:    &called,
				onRequest: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) },
			},
			RestMapperProvider: func() meta.RESTMapper { return s.restMapper },
			HostURL:            "https://cluster.example.com/k8s/clusters/c1",
			AllowedNamespaces:  []string{"default"},
		})
		_, err := rt.RoundTrip(httptest.NewRequest("GET", "/k8s/clusters/c1/api/v1/namespaces/other/pods", nil))
		s.Error(err)
		_, err = rt.RoundTrip(httptest.NewRequest("GET", "/k8s/clusters/c1/api/v1/namespaces/default/pods", nil))
		s.NoError(err)
		s.True(called)
	})
}

func TestAllowedNamespacesRoundTripper(t *testing.T) {
	suite.Run(t, new(AllowedNamespacesRoundTripperSuite))
}
