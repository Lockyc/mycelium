package graph

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

func RenderJSON(g Graph) ([]byte, error) {
	return json.MarshalIndent(g, "", "  ")
}

// ReadGraph parses what RenderJSON wrote: the one reader the CLI and the hub's
// /q share, so a read-side rule lands once.
func ReadGraph(data []byte) (Graph, error) {
	var g Graph
	if err := json.Unmarshal(data, &g); err != nil {
		return Graph{}, fmt.Errorf("parse %s: %w", GraphJSONName, err)
	}
	return g, nil
}

// entry is the render-level union of the two things that appear in the map: a
// scanned repo (Component) and a non-repo overlay node. They render identically
// bar the fields a node has no notion of (facts, status, tags), which are already
// rendered conditionally.
type entry struct {
	name       string
	summary    string
	macApp     bool
	status     string
	tags       []string
	builtWith  []string
	provides   []string
	usedBy     []string
	docIslands int // content+metadata island count; a rot flag, only rendered when > 0
}

// usedByNames flattens UsedByIndex to the distinct user names per entity, in
// order — the MAP.md line names each user once, whatever edge types it uses by.
func usedByNames(g Graph) map[string][]string {
	out := map[string][]string{}
	for target, refs := range UsedByIndex(g) {
		var names []string
		for _, r := range refs {
			if len(names) == 0 || names[len(names)-1] != r.From {
				names = append(names, r.From)
			}
		}
		out[target] = names
	}
	return out
}

func joinNonEmpty(sep string, parts ...string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}

func entries(g Graph) []entry {
	rev := usedByNames(g)
	out := make([]entry, 0, len(g.Components)+len(g.Nodes))
	for _, comp := range g.Components {
		provides := make([]string, 0, len(comp.Sidecar.Provides))
		for _, p := range comp.Sidecar.Provides {
			provides = append(provides, p.Name)
		}
		islands := 0
		if comp.DocGraph != nil {
			islands = len(comp.DocGraph.ContentIslands) + len(comp.DocGraph.MetadataIslands)
		}
		out = append(out, entry{
			name:       comp.Name,
			summary:    comp.Sidecar.Summary,
			macApp:     comp.Facts.MacApp,
			status:     comp.Sidecar.Status,
			tags:       comp.Sidecar.Tags,
			builtWith:  comp.Facts.Ecosystems,
			provides:   provides,
			usedBy:     rev[comp.Name],
			docIslands: islands,
		})
	}
	for _, n := range g.Nodes {
		out = append(out, entry{name: n.Name, summary: n.Summary, provides: n.Provides, usedBy: rev[n.Name]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

// RenderMarkdown builds the lossy map an agent reads into context to orient.
//
// It is component-first: each entry states what a thing is and what it provides,
// together. Lookup is graph.json's job — read to orient, query to extract.
func RenderMarkdown(g Graph) string {
	var b strings.Builder
	b.WriteString("# Mycelium map\n\n")

	// Frame the map for its reader: it is the "orient" surface, read whole into
	// context. Lookup is not its job — point at `myco query` as the first-class way
	// to query (it needs no knowledge of graph.json's shape, unlike jq). This also
	// self-describes the one lossy omission an agent can't otherwise tell is there —
	// each entry lists capability *names* but not their summaries/urls. Rendered
	// once, not per entry, so the map stays skimmable. (jq over graph.json is the
	// specific/programmatic path, documented in schema/graph.md, not here.)
	b.WriteString("A lossy overview to read whole and orient — *what exists, and when " +
		"does each apply?* To look anything up, **query the graph with `myco query`** " +
		"(the first-class way — it answers named questions without your needing to know " +
		"`graph.json`'s structure): `myco query` alone lists the queries; e.g. " +
		"`myco query capability <name>`, `myco query used-by <name>`. Capability " +
		"summaries and urls are dropped here to stay skimmable — recover them with " +
		"`myco query capability <name>`.\n\n")

	b.WriteString("## Components\n\n")
	for _, e := range entries(g) {
		fmt.Fprintf(&b, "### %s\n%s\n", e.name, e.summary)
		// Status is optional and most repos are not Mac apps, so join whichever is
		// present rather than assuming both — never a dangling separator ("_ · active_").
		macApp := ""
		if e.macApp {
			macApp = "mac app"
		}
		if meta := joinNonEmpty(" · ", macApp, e.status); meta != "" {
			fmt.Fprintf(&b, "_%s_\n", meta)
		}
		if len(e.provides) > 0 {
			bolded := make([]string, len(e.provides))
			for i, p := range e.provides {
				bolded[i] = "**" + p + "**"
			}
			fmt.Fprintf(&b, "Provides: %s\n", strings.Join(bolded, ", "))
		}
		if len(e.usedBy) > 0 {
			fmt.Fprintf(&b, "Used by: %s\n", strings.Join(e.usedBy, ", "))
		}
		if len(e.builtWith) > 0 {
			fmt.Fprintf(&b, "Built with: %s\n", strings.Join(e.builtWith, ", "))
		}
		if len(e.tags) > 0 {
			quoted := make([]string, len(e.tags))
			for i, t := range e.tags {
				quoted[i] = "`" + t + "`"
			}
			fmt.Fprintf(&b, "%s\n", strings.Join(quoted, " "))
		}
		// Doc-graph rot flag — only the exception surfaces in the lossy map (like
		// Shared capabilities): a clean doc-graph adds nothing; islands (unfindable
		// or unplaced docs) get one terse marker. Full digest lives in graph.json.
		if e.docIslands > 0 {
			fmt.Fprintf(&b, "docs: %d islands ⚠\n", e.docIslands)
		}
		b.WriteString("\n")
	}

	// Overlap is the one fact a component-first layout hides: with capabilities
	// listed per entry, "two components both do newsletter" is visible only by
	// noticing the same name twice, pages apart. So call out the multi-provider
	// capabilities, and only those. MAP.md has no capability index: almost every
	// capability has one provider, so an index restates component names, and an
	// entry already states its own capabilities.
	//
	// Omitted entirely when empty, unlike the orphan section below: an absent
	// overlap list is not a defect signal, and nothing is missing from the map
	// when it is absent — every capability still appears on its own entry.
	shared := make([]string, 0, len(g.Capabilities))
	for name, provs := range g.Capabilities {
		if len(provs) > 1 {
			shared = append(shared, name)
		}
	}
	if len(shared) > 0 {
		sort.Strings(shared)
		b.WriteString("## Shared capabilities\n\n")
		b.WriteString("Provided by more than one component — check both before adding a third.\n\n")
		for _, name := range shared {
			fmt.Fprintf(&b, "- **%s** — %s\n", name, strings.Join(g.Capabilities[name], ", "))
		}
		b.WriteString("\n")
	}

	if len(g.Edges) > 0 {
		b.WriteString("## Relationships\n\n")
		for _, e := range g.Edges {
			fmt.Fprintf(&b, "- %s %s %s\n", e.From, e.Type, e.To)
		}
	}

	// Always rendered so a consuming agent learns the section exists — an absent
	// section can't be told apart from "feature not present", but an explicit
	// "None" says the ecosystem is fully documented. Repos that intentionally
	// lack a sidecar are already filtered out via the overlay ignore list.
	//
	// The blurb must read as a DEFECT REPORT, not a workaround: wording that
	// frames an orphan as a normal alternate path lets the reader proceed without
	// noticing anything is wrong. This section's reader is the only routine
	// reader the signal has; if the wording doesn't prompt a fix, nothing does.
	b.WriteString("\n## Undocumented repos\n\n")
	if len(g.Orphans) == 0 && len(g.InvalidSidecars) == 0 {
		b.WriteString("_None — every scanned repo has an entry above._\n")
	}
	if len(g.Orphans) > 0 {
		b.WriteString("**Gaps in this map, not a normal state.** Each repo below was scanned " +
			"but carries no `mycelium.toml`, so its purpose and capabilities are missing here — " +
			"treat this map as incomplete while any remain.\n\n" +
			"Read such a repo directly for now. **If you are working in one, close the gap in " +
			"that change:** commit a `mycelium.toml` (identity + `provides`), or add its id to " +
			"the overlay's `ignore` list if it is deliberately undocumented. Already added one " +
			"and still see it here? Check the filename — `mycelium.toml` is the only name read.\n\n")
		orphans := append([]Orphan(nil), g.Orphans...)
		sort.Slice(orphans, func(i, j int) bool { return orphans[i].Name < orphans[j].Name })
		for _, o := range orphans {
			fmt.Fprintf(&b, "- **%s** — %s\n", o.Name, o.ID)
		}
	}
	// A broken sidecar is the same defect as a missing one: the repo has no entry.
	if len(g.InvalidSidecars) > 0 {
		if len(g.Orphans) > 0 {
			b.WriteString("\n")
		}
		b.WriteString("**Broken sidecars: gaps in this map, not a normal state.** Each repo below " +
			"commits a `mycelium.toml` that could not be read or parsed, so it has no entry " +
			"above. **If you are working in one, fix the file in that change**; " +
			"`myco validate mycelium.toml` names the problem.\n\n")
		invalid := append([]InvalidSidecar(nil), g.InvalidSidecars...)
		sort.Slice(invalid, func(i, j int) bool { return invalid[i].Name < invalid[j].Name })
		for _, inv := range invalid {
			fmt.Fprintf(&b, "- **%s** — %s: `mycelium.toml` could not be read or parsed: %s\n",
				inv.Name, inv.ID, strings.Join(strings.Fields(inv.Error), " "))
		}
	}
	return b.String()
}
