package scan

import (
	"errors"
	"fmt"
	"strings"

	"github.com/lockyc/mycelium/internal/graph"
)

type Options struct {
	Node          string
	Source        string
	Now           string
	FallbackHost  string
	ExcludeOwners []string
	Ref           string // git ref to read sidecars from; "" or absent → HEAD

	// DocGraph runs docgraph for a repo at a git ref; nil uses the real runDocGraph.
	// Injected so tests need no docgraph binary.
	DocGraph DocGraphFunc

	// Visibility asks each component's forge whether its repo is public. Off by
	// default: it is the only thing scan does over the network.
	Visibility bool
	// APIBase maps a forge host to its repos API prefix; nil uses DefaultAPIBase.
	APIBase func(host string) string
}

func Scan(roots []string, opts Options) (graph.Manifest, error) {
	deny := map[string]bool{}
	for _, o := range opts.ExcludeOwners {
		deny[o] = true
	}

	repos, err := DiscoverRepos(roots)
	if err != nil {
		return graph.Manifest{}, err
	}

	run := opts.DocGraph
	if run == nil {
		run = runDocGraph
	}

	m := graph.Manifest{Node: opts.Node, Source: opts.Source, ScannedAt: opts.Now}
	for _, r := range repos {
		if deny[r.Owner] {
			continue
		}
		ref := resolveRef(r, opts.Ref)
		// One repo's broken sidecar never fails the node's scan: it is recorded
		// for the audit and the rest of the node still reaches the hub.
		invalid := func(err error) {
			m.InvalidSidecars = append(m.InvalidSidecars, graph.InvalidSidecar{
				ID:    repoID(r, opts.FallbackHost),
				Name:  r.Name,
				Error: err.Error(),
				Path:  r.Dir,
			})
		}
		data, found, err := sidecarAtRef(r, ref)
		if err != nil {
			invalid(err)
			continue
		}
		if !found {
			m.Orphans = append(m.Orphans, graph.Orphan{
				ID:   repoID(r, opts.FallbackHost),
				Name: r.Name,
				Path: r.Dir,
			})
			continue
		}
		sc, err := graph.ParseSidecar(data)
		if err != nil {
			invalid(err)
			continue
		}
		commit, _ := r.Git("rev-parse", ref).Output()
		comp := graph.Component{
			ID:      repoID(r, opts.FallbackHost),
			Name:    sc.Name,
			Commit:  strings.TrimRight(string(commit), "\r\n"),
			Sidecar: sc,
			Facts:   DetectFacts(r, ref),
			Pins:    DetectPins(r, ref),
		}
		// Best-effort doc-graph: docgraph reads the committed ref from the object
		// store (docgraph v3.1.0+), so this runs on bare repos too and reflects the
		// exact scanned ref. A failure is non-fatal: the component carries no
		// doc-graph, and the warning says why, since a missing digest otherwise
		// reads as a repo with no doc rot.
		if raw, err := run(r.Dir, ref); err == nil {
			if digest, derr := buildDigest(raw); derr != nil {
				fmt.Fprintf(stderr, "warning: %s: unreadable docgraph output, no doc-graph: %v\n", r.Dir, derr)
			} else if digest != nil {
				comp.DocGraph = digest
			}
		} else if !errors.Is(err, errDocGraphNotInstalled) {
			fmt.Fprintf(stderr, "warning: %s: no doc-graph: %v\n", r.Dir, err)
		}
		m.Components = append(m.Components, comp)
	}
	if opts.Visibility {
		fillVisibility(m.Components, opts.APIBase)
	}
	return m, nil
}
