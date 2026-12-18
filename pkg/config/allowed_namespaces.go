package config

import (
	"errors"
	"fmt"
	"path"
	"strings"
)

// IsNamespaceAllowed reports whether namespace matches one of the
// allowed_namespaces glob patterns (path.Match syntax). An empty pattern
// list means no restriction, so every namespace is allowed.
func IsNamespaceAllowed(namespace string, patterns []string) bool {
	if len(patterns) == 0 {
		return true
	}
	if namespace == "" {
		return false
	}
	for _, pattern := range patterns {
		if matched, err := path.Match(pattern, namespace); err == nil && matched {
			return true
		}
	}
	return false
}

// HasNamespaceRestriction reports whether allowed_namespaces restricts access.
func HasNamespaceRestriction(patterns []string) bool {
	return len(patterns) > 0
}

// FilterAllowedNamespaces returns the namespaces that match the patterns,
// keeping their order. With no patterns, it returns the input unchanged.
func FilterAllowedNamespaces(namespaces []string, patterns []string) []string {
	if !HasNamespaceRestriction(patterns) {
		return namespaces
	}
	allowed := make([]string, 0, len(namespaces))
	for _, ns := range namespaces {
		if IsNamespaceAllowed(ns, patterns) {
			allowed = append(allowed, ns)
		}
	}
	return allowed
}

// LiteralAllowedNamespace returns the single pattern when allowed_namespaces
// holds exactly one entry that contains no glob metacharacters.
func LiteralAllowedNamespace(patterns []string) (string, bool) {
	if len(patterns) != 1 || strings.ContainsAny(patterns[0], `*?[\`) {
		return "", false
	}
	return patterns[0], true
}

func validateAllowedNamespaces(patterns []string) error {
	var errs []error
	for i, pattern := range patterns {
		if strings.TrimSpace(pattern) == "" {
			errs = append(errs, fmt.Errorf("allowed_namespaces[%d]: pattern must not be empty", i))
			continue
		}
		if _, err := path.Match(pattern, ""); err != nil {
			errs = append(errs, fmt.Errorf("allowed_namespaces[%d]: invalid pattern %q: %w", i, pattern, err))
		}
	}
	return errors.Join(errs...)
}
