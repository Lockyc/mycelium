package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lockyc/mycelium/internal/audit"
	"github.com/lockyc/mycelium/internal/graph"
	"github.com/lockyc/mycelium/internal/hub"
	"github.com/lockyc/mycelium/internal/scan"
	"github.com/lockyc/mycelium/internal/transport"
)

func splitRoots(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// readToken reads a bearer token file. A path that is set but holds no token is
// an error: an unpopulated secret mount would otherwise leave hub ingest open, so
// running without a token is only possible by omitting the flag.
func readToken(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(b))
	if token == "" {
		return "", fmt.Errorf("token file %s is empty", path)
	}
	return token, nil
}

func runScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	roots := fs.String("roots", "", "comma-separated repo roots")
	node := fs.String("node", "", "node id")
	source := fs.String("source", "local-checkout", "source type")
	fallbackHost := fs.String("fallback-host", "", "host for repos with no origin remote")
	excludeOwners := fs.String("exclude-owners", "", "comma-separated owner dirs to skip (e.g. vendor)")
	ref := fs.String("ref", "", "git ref to read sidecars from; falls back to HEAD per-repo when absent (e.g. dev)")
	visibility := fs.Bool("visibility", false, "ask each repo's forge whether it is public (network)")
	out := fs.String("out", "", "manifest output path")
	push := fs.String("push", "", "hub URL to POST the manifest to (optional)")
	tokenFile := fs.String("token-file", "", "file holding the hub bearer token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// The hub refuses a manifest with no node id; say so before scanning the whole store.
	if *push != "" && *node == "" {
		return fmt.Errorf("scan --push needs --node (the hub rejects a manifest without a node id)")
	}
	rootList := splitRoots(*roots)
	if len(rootList) == 0 {
		return fmt.Errorf("scan needs --roots (comma-separated repo roots)")
	}
	token, err := readToken(*tokenFile)
	if err != nil {
		return err
	}
	m, err := scan.Scan(rootList, scan.Options{
		Node:          *node,
		Source:        *source,
		Now:           time.Now().UTC().Format(time.RFC3339),
		FallbackHost:  *fallbackHost,
		ExcludeOwners: splitRoots(*excludeOwners),
		Ref:           *ref,
		Visibility:    *visibility,
	})
	if err != nil {
		return err
	}
	// The hub replaces a node's manifest on each push, so an empty one (a root
	// whose share isn't mounted) would erase every repo the node holds.
	if len(m.Components)+len(m.Orphans)+len(m.InvalidSidecars) == 0 {
		return fmt.Errorf("no repos found under %s; refusing to write or push an empty manifest", strings.Join(rootList, ", "))
	}
	for _, o := range m.Orphans {
		fmt.Fprintln(os.Stderr, "warning: orphan (no committed mycelium.toml):", o.Path)
	}
	for _, inv := range m.InvalidSidecars {
		fmt.Fprintf(os.Stderr, "warning: invalid sidecar in %s: %s\n", inv.Path, inv.Error)
	}
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if *out == "" {
		fmt.Println(string(data))
	} else {
		if err := os.WriteFile(*out, data, 0o644); err != nil {
			return err
		}
	}
	if *push != "" {
		if err := transport.Push(*push, token, m); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "pushed manifest to", *push)
	}
	return nil
}

func runBuild(args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	manifests := fs.String("manifests", "", "dir of manifest .json files")
	overlayPath := fs.String("overlay", "", "overlay.toml path (optional)")
	dir := fs.String("dir", ".", "artifact dir (receives MAP.md + graph.json)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *manifests == "" {
		return fmt.Errorf("build: --manifests <dir> is required")
	}
	return hub.Build(*manifests, *overlayPath, *dir)
}

func runValidate(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: myco validate <mycelium.toml>")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	sc, err := graph.ParseSidecar(data)
	if err != nil {
		return err
	}
	if problems := append(graph.LintSidecar(sc), graph.LintSidecarKeys(data)...); len(problems) > 0 {
		return fmt.Errorf("%s %q: %s", graph.SidecarName, sc.Name, strings.Join(problems, "; "))
	}
	fmt.Printf("ok: %s — %s\n", sc.Name, sc.Summary)
	return nil
}

func runAudit(args []string) error {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	dir := fs.String("dir", ".", "artifact dir (with graph.json)")
	url := fs.String("url", os.Getenv("MYCELIUM_HUB"), "hub URL to fetch graph.json from (default $MYCELIUM_HUB); overrides --dir")
	if err := fs.Parse(args); err != nil {
		return err
	}
	effURL := graphURL(fs, *url)
	g, err := loadGraph(*dir, effURL)
	if err != nil {
		return err
	}
	// The staleness baseline (previous.json) lives beside a local graph.json; a
	// hub-read audit has no dir of its own to keep one in, so it skips that check.
	var prev []string
	if effURL == "" {
		if pd, err := os.ReadFile(filepath.Join(*dir, "previous.json")); err == nil {
			if err := json.Unmarshal(pd, &prev); err != nil {
				fmt.Fprintln(os.Stderr, "warning: ignoring unreadable previous.json:", err)
			}
		}
	}
	findings := audit.Audit(g, prev, time.Now())
	if effURL == "" {
		var ids []string
		for _, c := range g.Components {
			ids = append(ids, c.ID)
		}
		if idsData, err := json.Marshal(ids); err == nil {
			if err := os.WriteFile(filepath.Join(*dir, "previous.json"), idsData, 0o644); err != nil {
				fmt.Fprintln(os.Stderr, "warning: could not persist previous.json (staleness check disabled next run):", err)
			}
		}
	}
	for _, f := range findings {
		fmt.Printf("%s: %s\n", f.Kind, f.Detail)
	}
	if len(findings) > 0 {
		return fmt.Errorf("%d audit finding(s)", len(findings))
	}
	fmt.Println("audit: clean")
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	manifests := fs.String("manifests", "", "dir of manifest .json files")
	overlayPath := fs.String("overlay", "", "overlay.toml path (optional)")
	dir := fs.String("dir", ".", "artifact dir (built into, then served from)")
	ingestToken := fs.String("ingest-token-file", "", "file holding the ingest bearer token")
	addr := fs.String("addr", ":8080", "listen address")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *manifests == "" {
		return fmt.Errorf("serve: --manifests <dir> is required")
	}
	token, err := readToken(*ingestToken)
	if err != nil {
		return err
	}
	fmt.Println("serving map + graph + ingest on", *addr)
	return hub.Serve(*manifests, *overlayPath, *dir, token, *addr)
}
