package main

import (
	"path/filepath"
	"sort"
	"strings"
)

// resourceLabel returns the GitHub label for a component: r/<name> for
// resources and ds/<name> for data sources, with the grafana_ prefix stripped.
func resourceLabel(c component) string {
	name := strings.TrimPrefix(c.TFName, "grafana_")
	switch c.Type {
	case "terraform-resource":
		return "r/" + name
	case "terraform-data-source":
		return "ds/" + name
	}
	return ""
}

// labelsForPaths maps changed repository paths to resource and data source
// labels. Docs, examples and templates are matched by name; Go source files
// are matched against the source files found for each component, using the
// longest file prefix so e.g. resource_dashboard_permission.go doesn't also
// match grafana_dashboard.
func labelsForPaths(components []component, paths []string) []string {
	byDocPath := make(map[string][]string)
	for _, c := range components {
		label := resourceLabel(c)
		if label == "" {
			continue
		}
		kind := "resources"
		if c.Type == "terraform-data-source" {
			kind = "data-sources"
		}
		short := strings.TrimPrefix(c.TFName, "grafana_")
		for _, p := range []string{
			"examples/" + kind + "/" + c.TFName,
			"docs/" + kind + "/" + short + ".md",
			"templates/" + kind + "/" + short + ".md.tmpl",
		} {
			byDocPath[p] = append(byDocPath[p], label)
		}
	}

	seen := make(map[string]bool)
	add := func(labels ...string) {
		for _, l := range labels {
			seen[l] = true
		}
	}

	for _, p := range paths {
		p = strings.TrimPrefix(filepath.ToSlash(p), "/")

		if labels, ok := byDocPath[p]; ok {
			add(labels...)
			continue
		}
		if parts := strings.SplitN(p, "/", 4); len(parts) == 4 && parts[0] == "examples" {
			add(byDocPath[strings.Join(parts[:3], "/")]...)
			continue
		}

		dir, base := filepath.Dir(p), filepath.Base(p)
		longest := 0
		var matched []string
		for _, c := range components {
			label := resourceLabel(c)
			if label == "" {
				continue
			}
			for _, sf := range c.SourceFiles {
				prefix := strings.TrimSuffix(filepath.Base(sf), ".go")
				if filepath.Dir(sf) != dir || !strings.HasPrefix(base, prefix) {
					continue
				}
				switch {
				case len(prefix) > longest:
					longest, matched = len(prefix), []string{label}
				case len(prefix) == longest:
					matched = append(matched, label)
				}
			}
		}
		add(matched...)
	}

	labels := make([]string, 0, len(seen))
	for l := range seen {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	return labels
}
