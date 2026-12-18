package kubernetes

import (
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// namespaceNotAllowedError builds the error returned when allowed_namespaces
// rejects a request.
func namespaceNotAllowedError(namespace string, patterns []string) error {
	return fmt.Errorf("namespace %q is not allowed (allowed_namespaces: %s)", namespace, strings.Join(patterns, ", "))
}

// isNamespaceObject reports whether the resource represents a namespace
// itself (Namespace, or the OpenShift Project and ProjectRequest wrappers).
// These are cluster-scoped, but their name is a namespace name.
func isNamespaceObject(gvr schema.GroupVersionResource) bool {
	switch {
	case gvr.Group == "" && gvr.Resource == "namespaces":
		return true
	case gvr.Group == "project.openshift.io" && (gvr.Resource == "projects" || gvr.Resource == "projectrequests"):
		return true
	}
	return false
}

// checkNamespaceAllowed enforces allowed_namespaces. With no patterns
// configured it allows everything. Otherwise:
//   - Namespace/Project objects addressed by name must match a pattern;
//     creating one checks metadata.name in the body; listing them passes
//     (tools filter the result);
//   - requests scoped to a namespace must target a matching namespace;
//   - requests without a namespace pass only for cluster-scoped resources,
//     so cluster-wide lists and watches of namespaced resources are rejected.
func (rt *AccessControlRoundTripper) checkNamespaceAllowed(
	gvr schema.GroupVersionResource,
	gvk schema.GroupVersionKind,
	subresource, namespace, resourceName, method string,
	body []byte,
	cfg *config.Config,
) error {
	patterns := rt.currentAllowedNamespaces(cfg)
	if !config.HasNamespaceRestriction(patterns) {
		return nil
	}

	if namespace == "" && isNamespaceObject(gvr) {
		name := resourceName
		if name == "" && method == "POST" {
			name = objectNameFromBody(body)
			if name == "" {
				return fmt.Errorf("creating a %s without an explicit name is not allowed when allowed_namespaces is set", gvr.Resource)
			}
		}
		if name == "" {
			// Collection read (list/watch) of namespaces: allowed, the
			// namespaces_list and projects_list tools filter the result.
			return nil
		}
		if !config.IsNamespaceAllowed(name, patterns) {
			return namespaceNotAllowedError(name, patterns)
		}
		return nil
	}

	if namespace != "" {
		if !config.IsNamespaceAllowed(namespace, patterns) {
			return namespaceNotAllowedError(namespace, patterns)
		}
		return nil
	}

	namespaced, err := rt.isNamespacedResource(gvr, gvk, subresource)
	if err != nil {
		return fmt.Errorf("cannot determine the scope of %s, rejected because allowed_namespaces is set: %w", gvr.String(), err)
	}
	if namespaced {
		return fmt.Errorf("cluster-wide access to namespaced resource %s is not allowed; specify a namespace matching allowed_namespaces (%s)",
			gvr.GroupResource().String(), strings.Join(patterns, ", "))
	}
	return nil
}

// isNamespacedResource resolves whether the resource is namespace-scoped,
// using the REST mapper and falling back to raw discovery for subresource-only
// API groups whose entries have no Kind.
func (rt *AccessControlRoundTripper) isNamespacedResource(
	gvr schema.GroupVersionResource,
	gvk schema.GroupVersionKind,
	subresource string,
) (bool, error) {
	if gvk.Kind != "" {
		if restMapper := rt.restMapperProvider(); restMapper != nil {
			mapping, err := restMapper.RESTMapping(gvk.GroupKind(), gvk.Version)
			if err == nil {
				return mapping.Scope.Name() == meta.RESTScopeNameNamespace, nil
			}
		}
	}
	if rt.rawDiscovery != nil {
		groupVersion := gvr.GroupVersion().String()
		resources, err := rt.rawDiscovery.ServerResourcesForGroupVersion(groupVersion)
		if err == nil && resources != nil {
			name := gvr.Resource
			if subresource != "" {
				name += "/" + subresource
			}
			for _, r := range resources.APIResources {
				if r.Name == name {
					return r.Namespaced, nil
				}
			}
		}
	}
	return false, fmt.Errorf("resource scope unknown")
}

func objectNameFromBody(body []byte) string {
	var obj struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return ""
	}
	return obj.Metadata.Name
}
