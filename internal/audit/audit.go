package audit

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lockyc/mycelium/internal/graph"
)

type Finding struct {
	Kind   string
	Detail string
}

// StaleManifestAfter is how far a manifest may trail the freshest one, or the
// freshest may trail now, before the audit calls its node silent: long enough
// that a node between scheduled scans stays quiet, short enough that a retired
// or broken node surfaces within a few days.
const StaleManifestAfter = 72 * time.Hour

// Audit reports the graph's consistency findings. now is when the audit runs:
// the freshest manifest is checked against it, so a fleet whose only node, or
// every node, has stopped scanning is still reported.
func Audit(g graph.Graph, previousIDs []string, now time.Time) []Finding {
	var out []Finding
	if len(g.Sources) > 0 {
		newest, err := time.Parse(time.RFC3339, g.Sources[0].ScannedAt)
		if err == nil && now.Sub(newest) > StaleManifestAfter {
			out = append(out, Finding{Kind: "stale-manifest",
				Detail: fmt.Sprintf("node %s last scanned %s, %s ago, and no node is fresher: fix its scan or its push", g.Sources[0].Node, g.Sources[0].ScannedAt, now.Sub(newest).Round(time.Hour))})
		}
		for _, s := range g.Sources[1:] {
			at, perr := time.Parse(time.RFC3339, s.ScannedAt)
			if err == nil && perr == nil && newest.Sub(at) > StaleManifestAfter {
				out = append(out, Finding{Kind: "stale-manifest",
					Detail: fmt.Sprintf("node %s last scanned %s, %s behind the freshest — retire its manifest or fix its scan", s.Node, s.ScannedAt, newest.Sub(at).Round(time.Hour))})
			}
		}
	}
	for _, o := range g.Orphans {
		out = append(out, Finding{Kind: "orphan",
			Detail: fmt.Sprintf("repo without mycelium.toml: %s", o.ID)})
	}
	for _, inv := range g.InvalidSidecars {
		out = append(out, Finding{Kind: "invalid-sidecar",
			Detail: fmt.Sprintf("%s: %s", inv.ID, inv.Error)})
	}
	for _, e := range g.DanglingEdges {
		out = append(out, Finding{Kind: "dangling-edge",
			Detail: fmt.Sprintf("%s %s %s — %s", e.From, e.Type, e.To, e.Reason)})
	}
	for _, e := range g.Edges {
		if !graph.IsEdgeType(e.Type) {
			out = append(out, Finding{Kind: "invalid-edge-type",
				Detail: fmt.Sprintf("%s %s %s — unknown edge type, so it is left out of Used by", e.From, e.Type, e.To)})
		}
	}
	// Scan is lenient on status so one bad value never drops a repo; the audit
	// is where the fleet-wide view of that value lives.
	for _, c := range g.Components {
		for _, p := range graph.LintSidecar(c.Sidecar) {
			out = append(out, Finding{Kind: "invalid-value", Detail: fmt.Sprintf("%s: %s", c.ID, p)})
		}
	}
	for _, c := range g.Components {
		if c.DocGraph == nil {
			continue
		}
		// Version 0 is a payload with no schemaVersion at all — a broken docgraph, whose
		// empty digest would otherwise read as a repo with no doc-rot.
		if c.DocGraph.SchemaVersion != graph.DocGraphSchemaVersion {
			out = append(out, Finding{Kind: "docgraph-version",
				Detail: fmt.Sprintf("%s: docgraph schemaVersion %d, Mycelium reads %d", c.ID, c.DocGraph.SchemaVersion, graph.DocGraphSchemaVersion)})
			continue
		}
		islands := append(append([]string{}, c.DocGraph.ContentIslands...), c.DocGraph.MetadataIslands...)
		if len(islands) > 0 {
			out = append(out, Finding{Kind: "doc-rot",
				Detail: fmt.Sprintf("%s: %d island doc(s) — %s", c.ID, len(islands), strings.Join(islands, ", "))})
		}
	}
	// Names key edges, capabilities and every name-based query, so two entries
	// sharing one name are indistinguishable downstream: report each shared name
	// with everything that claims it.
	claims := map[string][]string{}
	var names []string
	claim := func(name, who string) {
		if claims[name] == nil {
			names = append(names, name)
		}
		claims[name] = append(claims[name], who)
	}
	for _, c := range g.Components {
		claim(c.Name, c.ID)
	}
	for _, n := range g.Nodes {
		claim(n.Name, "overlay node")
	}
	sort.Strings(names)
	for _, name := range names {
		if len(claims[name]) > 1 {
			out = append(out, Finding{Kind: "duplicate-name",
				Detail: fmt.Sprintf("%q is claimed by %s", name, strings.Join(claims[name], ", "))})
		}
	}
	present := map[string]bool{}
	for _, c := range g.Components {
		present[c.ID] = true
	}
	for _, id := range previousIDs {
		if !present[id] {
			out = append(out, Finding{Kind: "staleness", Detail: fmt.Sprintf("component gone since last run: %s", id)})
		}
	}
	return out
}
