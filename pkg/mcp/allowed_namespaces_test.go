package mcp

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/suite"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/config/configtest"
)

// AllowedNamespacesSuite checks that allowed_namespaces confines namespaced
// tools to matching namespaces while cluster-scoped resources stay reachable.
// The shared test data has pods in default, ns-1 and ns-2.
type AllowedNamespacesSuite struct {
	BaseMcpSuite
}

func (s *AllowedNamespacesSuite) SetupTest() {
	s.BaseMcpSuite.SetupTest()
	configtest.OverlayTOML(s.T(), &s.Cfg, `
		allowed_namespaces = [ "ns-[12]" ]
	`)
}

func (s *AllowedNamespacesSuite) text(result *mcp.CallToolResult) string {
	s.Require().NotEmpty(result.Content)
	return result.Content[0].(*mcp.TextContent).Text
}

func (s *AllowedNamespacesSuite) podNames(result *mcp.CallToolResult) []string {
	var decoded []unstructured.Unstructured
	s.Require().NoError(yaml.Unmarshal([]byte(s.text(result)), &decoded))
	names := make([]string, 0, len(decoded))
	for _, pod := range decoded {
		names = append(names, pod.GetNamespace()+"/"+pod.GetName())
	}
	return names
}

func (s *AllowedNamespacesSuite) TestPodsListFansOut() {
	s.InitMcpClient()
	result, err := s.CallTool("pods_list", map[string]interface{}{})
	s.Require().NoError(err)
	s.Require().False(result.IsError, s.text(result))
	names := s.podNames(result)
	s.Run("returns pods from allowed namespaces", func() {
		s.Contains(names, "ns-1/a-pod-in-ns-1")
		s.Contains(names, "ns-2/a-pod-in-ns-2")
	})
	s.Run("omits pods from other namespaces", func() {
		for _, name := range names {
			s.True(strings.HasPrefix(name, "ns-1/") || strings.HasPrefix(name, "ns-2/"), "unexpected pod %s", name)
		}
	})
}

func (s *AllowedNamespacesSuite) TestPodsListPagesAcrossNamespaces() {
	s.InitMcpClient()
	var seen []string
	cont := ""
	for page := 0; page < 10; page++ {
		args := map[string]interface{}{"limit": 1}
		if cont != "" {
			args["continue"] = cont
		}
		result, err := s.CallTool("pods_list", args)
		s.Require().NoError(err)
		s.Require().False(result.IsError, s.text(result))
		seen = append(seen, s.podNames(result)...)
		structured, _ := result.StructuredContent.(map[string]interface{})
		next, _ := structured["continue"].(string)
		if next == "" {
			break
		}
		cont = next
	}
	s.Contains(seen, "ns-1/a-pod-in-ns-1")
	s.Contains(seen, "ns-2/a-pod-in-ns-2")
	s.NotContains(seen, "default/a-pod-in-default")
}

func (s *AllowedNamespacesSuite) TestPodsListAsTable() {
	s.Cfg.ListOutput.SetForTest("table")
	s.InitMcpClient()
	result, err := s.CallTool("pods_list", map[string]interface{}{})
	s.Require().NoError(err)
	s.Require().False(result.IsError, s.text(result))
	out := s.text(result)
	s.Contains(out, "a-pod-in-ns-1")
	s.Contains(out, "a-pod-in-ns-2")
	s.NotContains(out, "a-pod-in-default")
}

func (s *AllowedNamespacesSuite) TestNamespacedCallsOutsideAllowlist() {
	s.InitMcpClient()
	cases := []struct {
		tool string
		args map[string]interface{}
	}{
		{"pods_get", map[string]interface{}{"namespace": "default", "name": "a-pod-in-default"}},
		{"pods_delete", map[string]interface{}{"namespace": "default", "name": "a-pod-in-default"}},
		{"pods_log", map[string]interface{}{"namespace": "default", "name": "a-pod-in-default"}},
		{"pods_exec", map[string]interface{}{"namespace": "default", "name": "a-pod-in-default", "command": []interface{}{"ls"}}},
		{"pods_list_in_namespace", map[string]interface{}{"namespace": "default"}},
		{"resources_get", map[string]interface{}{"apiVersion": "v1", "kind": "ConfigMap", "namespace": "default", "name": "a-configmap-to-delete"}},
		{"resources_create_or_update", map[string]interface{}{"resource": "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: kube-system\n"}},
	}
	for _, tc := range cases {
		s.Run(tc.tool+" is rejected", func() {
			result, err := s.CallTool(tc.tool, tc.args)
			s.Require().NoError(err)
			s.True(result.IsError, "expected %s to fail", tc.tool)
			s.Contains(s.text(result), "is not allowed (allowed_namespaces: ns-[12])")
		})
	}
	s.Run("the pod outside the allowlist still exists", func() {
		_, err := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig()).CoreV1().Pods("default").
			Get(s.T().Context(), "a-pod-in-default", metav1.GetOptions{})
		s.NoError(err)
	})
}

func (s *AllowedNamespacesSuite) TestNamespacedCallsInsideAllowlist() {
	s.InitMcpClient()
	result, err := s.CallTool("pods_get", map[string]interface{}{"namespace": "ns-1", "name": "a-pod-in-ns-1"})
	s.Require().NoError(err)
	s.False(result.IsError, s.text(result))
}

func (s *AllowedNamespacesSuite) TestClusterScopedResources() {
	s.InitMcpClient()
	s.Run("cluster roles can be listed", func() {
		result, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole"})
		s.Require().NoError(err)
		s.False(result.IsError, s.text(result))
		s.Contains(s.text(result), "cluster-admin")
	})
	s.Run("nodes can be listed", func() {
		result, err := s.CallTool("resources_list", map[string]interface{}{"apiVersion": "v1", "kind": "Node"})
		s.Require().NoError(err)
		s.False(result.IsError, s.text(result))
	})
}

func (s *AllowedNamespacesSuite) TestNamespacesList() {
	s.InitMcpClient()
	result, err := s.CallTool("namespaces_list", map[string]interface{}{})
	s.Require().NoError(err)
	s.Require().False(result.IsError, s.text(result))
	var decoded []unstructured.Unstructured
	s.Require().NoError(yaml.Unmarshal([]byte(s.text(result)), &decoded))
	var names []string
	for _, ns := range decoded {
		names = append(names, ns.GetName())
	}
	s.ElementsMatch([]string{"ns-1", "ns-2"}, names)
}

func (s *AllowedNamespacesSuite) TestEventsList() {
	client := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	for _, ns := range []string{"ns-1", "default"} {
		event, err := client.CoreV1().Events(ns).Create(s.T().Context(), &corev1.Event{
			ObjectMeta:     metav1.ObjectMeta{GenerateName: "allowed-ns-event-"},
			InvolvedObject: corev1.ObjectReference{APIVersion: "v1", Kind: "Pod", Name: "allowed-ns-pod-" + ns, Namespace: ns},
			Type:           "Normal",
			Reason:         "AllowedNamespaces",
			Message:        "event in " + ns,
		}, metav1.CreateOptions{})
		s.Require().NoError(err)
		// Events in the shared namespaces would leak into other suites.
		s.T().Cleanup(func() {
			_ = client.CoreV1().Events(ns).Delete(context.Background(), event.Name, metav1.DeleteOptions{})
		})
	}
	s.InitMcpClient()
	result, err := s.CallTool("events_list", map[string]interface{}{})
	s.Require().NoError(err)
	s.Require().False(result.IsError, s.text(result))
	events := decodeEvents(s.T(), result)
	var messages []string
	for _, event := range events {
		s.Contains([]string{"ns-1", "ns-2"}, event["Namespace"], "unexpected event %#v", event)
		message, _ := event["Message"].(string)
		messages = append(messages, message)
	}
	s.Contains(messages, "event in ns-1")
	s.NotContains(messages, "event in default")
}

func (s *AllowedNamespacesSuite) TestHelmListAllNamespaces() {
	s.Cfg.Toolsets.SetForTest(append(s.Cfg.Toolsets.Get(), "helm"))
	client := kubernetes.NewForConfigOrDie(test.EnvTestRestConfig())
	clearHelmReleases(s.T().Context(), client)
	for _, ns := range []string{"ns-1", "default"} {
		name := "release-allowed-" + ns
		// Releases in the shared namespaces would leak into the Helm suite.
		s.T().Cleanup(func() {
			_ = client.CoreV1().Secrets(ns).Delete(context.Background(), "sh.helm.release.v1."+name, metav1.DeleteOptions{})
		})
		_, err := client.CoreV1().Secrets(ns).Create(s.T().Context(), &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:   "sh.helm.release.v1." + name,
				Labels: map[string]string{"owner": "helm", "name": name},
			},
			Data: map[string][]byte{
				"release": []byte(base64.StdEncoding.EncodeToString([]byte(
					`{"name":"` + name + `","namespace":"` + ns + `","info":{"status":"deployed"}}`))),
			},
		}, metav1.CreateOptions{})
		s.Require().NoError(err)
	}
	s.InitMcpClient()
	result, err := s.CallTool("helm_list", map[string]interface{}{"all_namespaces": true})
	s.Require().NoError(err)
	s.Require().False(result.IsError, s.text(result))
	s.Contains(s.text(result), "release-allowed-ns-1")
	s.NotContains(s.text(result), "release-allowed-default")
}

func (s *AllowedNamespacesSuite) TestReload() {
	s.InitMcpClient()
	args := map[string]interface{}{"namespace": "default", "name": "a-pod-in-default"}
	s.Run("default is rejected before reload", func() {
		result, err := s.CallTool("pods_get", args)
		s.Require().NoError(err)
		s.True(result.IsError)
	})
	s.Run("default is reachable after it is added by a reload", func() {
		next := config.New()
		next.KubeConfig.SetForTest(s.Cfg.KubeConfig.Get())
		next.ReadOnly.SetForTest(s.Cfg.ReadOnly.Get())
		next.Toolsets.SetForTest(s.Cfg.Toolsets.Get())
		next.ListOutput.SetForTest(s.Cfg.ListOutput.Get())
		next.AllowedNamespaces.SetForTest([]string{"ns-[12]", "default"})
		s.Require().NoError(s.mcpServer.ReloadConfiguration(s.T().Context(), next))
		result, err := s.CallTool("pods_get", args)
		s.Require().NoError(err)
		s.False(result.IsError, s.text(result))
	})
}

func TestAllowedNamespaces(t *testing.T) {
	suite.Run(t, new(AllowedNamespacesSuite))
}
