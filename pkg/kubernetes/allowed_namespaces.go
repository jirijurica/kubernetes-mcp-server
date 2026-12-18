package kubernetes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

// fanOutContinuePrefix marks continue tokens produced by a fan-out list, so a
// token from a single-namespace list is never mistaken for one.
const fanOutContinuePrefix = "kmcp-ns."

// fanOutPosition is the decoded form of a fan-out continue token: the index of
// the namespace to resume in and that namespace's own continue token.
type fanOutPosition struct {
	Index    int    `json:"i"`
	Continue string `json:"c,omitempty"`
}

// EncodeFanOutContinue builds the continue token that resumes a fan-out list
// at namespace index with that namespace's own continue token.
func EncodeFanOutContinue(index int, innerContinue string) string {
	raw, _ := json.Marshal(fanOutPosition{Index: index, Continue: innerContinue})
	return fanOutContinuePrefix + base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeFanOutContinue parses a token built by EncodeFanOutContinue. An empty
// token starts at the first namespace.
func DecodeFanOutContinue(token string) (index int, innerContinue string, err error) {
	if token == "" {
		return 0, "", nil
	}
	encoded, ok := strings.CutPrefix(token, fanOutContinuePrefix)
	if !ok {
		return 0, "", fmt.Errorf("invalid continue token for a list across allowed_namespaces")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return 0, "", fmt.Errorf("invalid continue token for a list across allowed_namespaces: %w", err)
	}
	var pos fanOutPosition
	if err = json.Unmarshal(raw, &pos); err != nil {
		return 0, "", fmt.Errorf("invalid continue token for a list across allowed_namespaces: %w", err)
	}
	if pos.Index < 0 {
		return 0, "", fmt.Errorf("invalid continue token for a list across allowed_namespaces: negative index")
	}
	return pos.Index, pos.Continue, nil
}

// FanOutListFunc lists one page of a single namespace. It returns how many
// items it added to the caller's result and the page's continue token.
type FanOutListFunc func(ctx context.Context, namespace string, options metav1.ListOptions) (count int, continueToken string, err error)

// FanOutList runs listFn over namespaces in order, honouring options.Limit and
// options.Continue across namespaces. It returns the continue token for the
// next page, or "" when every namespace is exhausted.
func FanOutList(ctx context.Context, namespaces []string, options metav1.ListOptions, listFn FanOutListFunc) (string, error) {
	start, inner, err := DecodeFanOutContinue(options.Continue)
	if err != nil {
		return "", err
	}
	limit := options.Limit
	remaining := limit
	for i := start; i < len(namespaces); i++ {
		pageOptions := options
		pageOptions.Continue = inner
		if limit > 0 {
			pageOptions.Limit = remaining
		}
		count, next, listErr := listFn(ctx, namespaces[i], pageOptions)
		if listErr != nil {
			return "", fmt.Errorf("namespace %q: %w", namespaces[i], listErr)
		}
		inner = ""
		if limit > 0 {
			remaining -= int64(count)
		}
		if next != "" {
			if limit > 0 && remaining <= 0 {
				return EncodeFanOutContinue(i, next), nil
			}
			// The server stopped early: keep reading this namespace.
			inner = next
			i--
			continue
		}
		if limit > 0 && remaining <= 0 {
			if i+1 < len(namespaces) {
				return EncodeFanOutContinue(i+1, ""), nil
			}
			return "", nil
		}
	}
	return "", nil
}

// AllowedNamespaceNames returns the sorted names of existing namespaces that
// match allowed_namespaces, and whether a restriction is configured at all.
// When the identity cannot list namespaces, patterns without glob
// metacharacters are used as namespace names.
func (c *Core) AllowedNamespaceNames(ctx context.Context) ([]string, bool, error) {
	patterns := c.AllowedNamespaces()
	if !config.HasNamespaceRestriction(patterns) {
		return nil, false, nil
	}
	var names []string
	list, err := c.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err == nil {
		for _, ns := range list.Items {
			names = append(names, ns.Name)
		}
		names = config.FilterAllowedNamespaces(names, patterns)
	} else {
		for _, pattern := range patterns {
			if !strings.ContainsAny(pattern, `*?[\`) {
				names = append(names, pattern)
			}
		}
		if len(names) == 0 {
			return nil, true, fmt.Errorf("cannot list namespaces to expand allowed_namespaces patterns: %w", err)
		}
	}
	sort.Strings(names)
	names = dedupSorted(names)
	return names, true, nil
}

func dedupSorted(values []string) []string {
	out := values[:0]
	for i, v := range values {
		if i == 0 || v != values[i-1] {
			out = append(out, v)
		}
	}
	return out
}
