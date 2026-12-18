package kubernetes

import (
	"context"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func (c *Core) NamespacesList(ctx context.Context, options api.ListOptions) (runtime.Unstructured, error) {
	ret, err := c.ResourcesList(ctx, &schema.GroupVersionKind{
		Group: "", Version: "v1", Kind: "Namespace",
	}, "", options)
	if err != nil {
		return nil, err
	}
	return filterNamespaceList(ret, c.AllowedNamespaces()), nil
}

func (c *Core) ProjectsList(ctx context.Context, options api.ListOptions) (runtime.Unstructured, error) {
	ret, err := c.ResourcesList(ctx, &schema.GroupVersionKind{
		Group: "project.openshift.io", Version: "v1", Kind: "Project",
	}, "", options)
	if err != nil {
		return nil, err
	}
	return filterNamespaceList(ret, c.AllowedNamespaces()), nil
}

// filterNamespaceList drops Namespace or Project entries that do not match
// allowed_namespaces. It handles both object lists and server-side Tables.
func filterNamespaceList(list runtime.Unstructured, patterns []string) runtime.Unstructured {
	if !config.HasNamespaceRestriction(patterns) || list == nil {
		return list
	}
	if ul, ok := list.(*unstructured.UnstructuredList); ok {
		kept := ul.Items[:0]
		for _, item := range ul.Items {
			if config.IsNamespaceAllowed(item.GetName(), patterns) {
				kept = append(kept, item)
			}
		}
		ul.Items = kept
		return ul
	}
	obj := list.UnstructuredContent()
	rows, ok := obj["rows"].([]interface{})
	if !ok {
		return list
	}
	nameColumn := tableNameColumn(obj)
	if nameColumn < 0 {
		return list
	}
	kept := make([]interface{}, 0, len(rows))
	for _, r := range rows {
		row, _ := r.(map[string]interface{})
		cells, _ := row["cells"].([]interface{})
		if nameColumn < len(cells) {
			if name, _ := cells[nameColumn].(string); config.IsNamespaceAllowed(name, patterns) {
				kept = append(kept, r)
			}
		}
	}
	obj["rows"] = kept
	return list
}

func tableNameColumn(table map[string]interface{}) int {
	columns, _ := table["columnDefinitions"].([]interface{})
	for i, c := range columns {
		if column, ok := c.(map[string]interface{}); ok && column["name"] == "Name" {
			return i
		}
	}
	return -1
}
