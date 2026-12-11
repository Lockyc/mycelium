package audit

import (
	"strings"
	"testing"
	"time"

	"github.com/lockyc/mycelium/internal/graph"
)

// testNow is a day after the freshest source in TestAuditReportsStaleManifest,
// so only a test that means to age a manifest past StaleManifestAfter does.
var testNow = time.Date(2026, 10, 25, 8, 0, 0, 0, time.UTC)

func TestAuditFindsAllKinds(t *testing.T) {
	g := graph.Graph{
		Components: []graph.Component{{ID: "github.com/acme/widgets"}},
		Orphans:    []graph.Orphan{{ID: "github.com/acme/gadgets", Name: "gadgets", Path: "/repos/gadgets"}},
		DanglingEdges: []graph.DanglingEdge{{
			Edge:   graph.Edge{From: "x", To: "ghost", Type: "consumes"},
			Reason: `target "ghost" is not provided by anything`,
		}},
	}
	findings := Audit(g,
		[]string{"github.com/acme/removed"}, // previously present, now missing
		testNow,
	)
	kinds := map[string]int{}
	for _, f := range findings {
		kinds[f.Kind]++
	}
	if kinds["orphan"] != 1 || kinds["dangling-edge"] != 1 || kinds["staleness"] != 1 {
		t.Fatalf("bad findings: %+v", findings)
	}
}

func TestAuditReportsOutOfSchemaValues(t *testing.T) {
	g := graph.Graph{Components: []graph.Component{
		{ID: "github.com/x/site", Name: "site", Sidecar: graph.Sidecar{Status: "alpha"}},
		{ID: "github.com/x/ok", Name: "ok", Sidecar: graph.Sidecar{Status: "active"}},
		{ID: "github.com/x/bare", Name: "bare"},
	}}
	var got []string
	for _, f := range Audit(g, nil, testNow) {
		if f.Kind == "invalid-value" {
			got = append(got, f.Detail)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "github.com/x/site") || !strings.Contains(got[0], `status "alpha"`) {
		t.Fatalf("want a status finding for github.com/x/site only, got %q", got)
	}
}

func TestAuditReportsDocRot(t *testing.T) {
	g := graph.Graph{Components: []graph.Component{
		{ID: "github.com/x/rotty", Name: "rotty", DocGraph: &graph.DocGraphDigest{
			SchemaVersion: 1, DocCount: 5, ContentIslands: []string{"docs/a.md"}, MetadataIslands: []string{"docs/b.md"}}},
		{ID: "github.com/x/clean", Name: "clean", DocGraph: &graph.DocGraphDigest{SchemaVersion: 1, DocCount: 3}},
	}}
	found := Audit(g, nil, testNow)
	var rot int
	for _, f := range found {
		if f.Kind == "doc-rot" {
			rot++
			if !strings.Contains(f.Detail, "github.com/x/rotty") || !strings.Contains(f.Detail, "docs/a.md") {
				t.Fatalf("doc-rot detail should name the repo + islands: %q", f.Detail)
			}
		}
	}
	if rot != 1 {
		t.Fatalf("want exactly one doc-rot finding (only rotty), got %d", rot)
	}
}

func TestAuditReportsUnknownDocgraphVersion(t *testing.T) {
	g := graph.Graph{Components: []graph.Component{
		{ID: "github.com/x/newer", Name: "newer", DocGraph: &graph.DocGraphDigest{SchemaVersion: 2}},
		// no schemaVersion at all: a broken docgraph, not a clean repo
		{ID: "github.com/x/unversioned", Name: "unversioned", DocGraph: &graph.DocGraphDigest{}},
	}}
	found := Audit(g, nil, testNow)
	for _, id := range []string{"github.com/x/newer", "github.com/x/unversioned"} {
		var ok bool
		for _, f := range found {
			if f.Kind == "docgraph-version" && strings.Contains(f.Detail, id) {
				ok = true
			}
		}
		if !ok {
			t.Fatalf("expected a docgraph-version finding for %s: %+v", id, found)
		}
	}
}

func TestAuditReportsStaleManifest(t *testing.T) {
	g := graph.Graph{Sources: []graph.Source{
		{Node: "forgejo", ScannedAt: "2026-10-24T08:00:00Z"},
		{Node: "laptop", ScannedAt: "2026-10-23T08:00:00Z"},  // a day behind: between runs
		{Node: "retired", ScannedAt: "2026-10-01T08:00:00Z"}, // weeks behind: silent
	}}
	var stale []string
	for _, f := range Audit(g, nil, testNow) {
		if f.Kind == "stale-manifest" {
			stale = append(stale, f.Detail)
		}
	}
	if len(stale) != 1 || !strings.Contains(stale[0], "retired") {
		t.Fatalf("want one stale-manifest finding, for retired: %v", stale)
	}
}

func TestAuditReportsALoneSilentNode(t *testing.T) {
	g := graph.Graph{Sources: []graph.Source{{Node: "only", ScannedAt: "2026-10-01T08:00:00Z"}}}
	var stale []string
	for _, f := range Audit(g, nil, testNow) {
		if f.Kind == "stale-manifest" {
			stale = append(stale, f.Detail)
		}
	}
	if len(stale) != 1 || !strings.Contains(stale[0], "only") {
		t.Fatalf("want one stale-manifest finding for the lone node: %v", stale)
	}
	fresh := graph.Graph{Sources: []graph.Source{{Node: "only", ScannedAt: "2026-10-25T00:00:00Z"}}}
	for _, f := range Audit(fresh, nil, testNow) {
		if f.Kind == "stale-manifest" {
			t.Fatalf("a lone node between scans is not stale: %v", f)
		}
	}
}

func TestAuditReportsDuplicateNames(t *testing.T) {
	g := graph.Graph{
		Components: []graph.Component{
			{ID: "github.com/a/substrate", Name: "substrate"},
			{ID: "git.example.com/b/substrate", Name: "substrate"},
			{ID: "github.com/a/unique", Name: "unique"},
			{ID: "github.com/a/postgres", Name: "postgres"},
		},
		Nodes: []graph.OverlayNode{{Name: "postgres"}},
	}
	var got []string
	for _, f := range Audit(g, nil, testNow) {
		if f.Kind == "duplicate-name" {
			got = append(got, f.Detail)
		}
	}
	want := []string{
		`"postgres" is claimed by github.com/a/postgres, overlay node`,
		`"substrate" is claimed by github.com/a/substrate, git.example.com/b/substrate`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("duplicate-name findings = %q, want %q", got, want)
	}
}

func TestAuditReportsInvalidEdgeType(t *testing.T) {
	g := graph.Graph{Edges: []graph.Edge{
		{From: "a", To: "b", Type: "depends-on"},
		{From: "a", To: "c", Type: "depend-on"},
	}}
	var got []string
	for _, f := range Audit(g, nil, testNow) {
		if f.Kind == "invalid-edge-type" {
			got = append(got, f.Detail)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "a depend-on c") {
		t.Fatalf("want one invalid-edge-type finding for the typo, got %q", got)
	}
}

func TestAuditReportsInvalidSidecar(t *testing.T) {
	g := graph.Graph{InvalidSidecars: []graph.InvalidSidecar{
		{ID: "github.com/acme/broken", Name: "broken", Error: `mycelium.toml "broken": missing required field 'summary'`},
	}}
	found := Audit(g, nil, testNow)
	if len(found) != 1 || found[0].Kind != "invalid-sidecar" ||
		!strings.Contains(found[0].Detail, "github.com/acme/broken") || !strings.Contains(found[0].Detail, "summary") {
		t.Fatalf("want one invalid-sidecar finding naming the repo and cause, got %+v", found)
	}
}
