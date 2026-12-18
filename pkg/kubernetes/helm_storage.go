package kubernetes

import (
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// helmStorageHeader marks requests made by Helm's release storage driver.
// It is added by the client from NewHelmStorageClientset, read and removed by
// the AccessControlRoundTripper, and never sent to the API server. Tool
// requests cannot set it, because no tool controls request headers.
const helmStorageHeader = "X-Kubernetes-Mcp-Server-Helm-Storage"

// helmReleaseSecretPrefix is the name prefix of Secrets Helm stores releases in.
const helmReleaseSecretPrefix = "sh.helm.release.v1."

// NewHelmStorageClientset returns a clientset for Helm's Secret release
// storage. Its requests carry an internal marker so that denied_resources
// does not block Helm release Secrets, while tools stay blocked. Every other
// check (allowed_namespaces, validation, confirmation) still applies.
func NewHelmStorageClientset(restConfig *rest.Config) (kubernetes.Interface, error) {
	cfg := rest.CopyConfig(restConfig)
	// JSON bodies let the access control check read the name of a created
	// release Secret; protobuf bodies would be rejected.
	cfg.ContentType = "application/json"
	cfg.AcceptContentTypes = "application/json"
	// Wrap last so the marker is set before the access control check runs.
	cfg.Wrap(func(rt http.RoundTripper) http.RoundTripper {
		return &helmStorageRoundTripper{delegate: rt}
	})
	return kubernetes.NewForConfig(cfg)
}

type helmStorageRoundTripper struct {
	delegate http.RoundTripper
}

func (h *helmStorageRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(helmStorageHeader, "true")
	return h.delegate.RoundTrip(req)
}

// isHelmReleaseSecretRequest reports whether a marked request only touches
// Helm release Secrets: a named Secret with the Helm release prefix, or a
// list/watch filtered by the owner=helm label.
func isHelmReleaseSecretRequest(gvk schema.GroupVersionKind, subresource, resourceName, verb, labelSelector string, body []byte) bool {
	if gvk.Group != "" || gvk.Version != "v1" || gvk.Kind != "Secret" || subresource != "" {
		return false
	}
	switch verb {
	case "get", "update", "patch", "delete":
		return strings.HasPrefix(resourceName, helmReleaseSecretPrefix)
	case "create":
		return strings.HasPrefix(objectNameFromBody(body), helmReleaseSecretPrefix)
	case "list":
		selector, err := labels.Parse(labelSelector)
		if err != nil {
			return false
		}
		requirements, _ := selector.Requirements()
		for _, r := range requirements {
			if r.Key() == "owner" && (r.Operator() == selection.Equals || r.Operator() == selection.DoubleEquals) {
				values := r.Values().UnsortedList()
				return len(values) == 1 && values[0] == "helm"
			}
		}
		return false
	}
	return false
}
