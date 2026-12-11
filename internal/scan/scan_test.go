package scan

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lockyc/mycelium/internal/graph"
)

func commitSidecar(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "mycelium.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", "mycelium.toml")
	run(t, dir, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "-m", "x")
}

func TestScanComponentsOrphansAndDenylist(t *testing.T) {
	root := t.TempDir()

	// own repo with a committed sidecar (working tree)
	widgets := filepath.Join(root, "acme", "widgets")
	mkWorking(t, widgets)
	run(t, widgets, "remote", "add", "origin", "git@github.com:acme/widgets.git")
	commitSidecar(t, widgets, "name=\"widgets\"\nsummary=\"w\"\n")

	// own repo with NO sidecar -> orphan
	gadgets := filepath.Join(root, "acme", "gadgets")
	mkWorking(t, gadgets)
	run(t, gadgets, "remote", "add", "origin", "git@github.com:acme/gadgets.git")
	run(t, gadgets, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x")

	// vendor repo (denied) -> neither component nor orphan
	up := filepath.Join(root, "vendor", "upstream")
	mkWorking(t, up)
	run(t, up, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "x")

	m, err := Scan([]string{root}, Options{
		Node: "test", Source: "local", Now: "2026-07-04T00:00:00Z",
		FallbackHost: "git.example.com", ExcludeOwners: []string{"vendor"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Components) != 1 || m.Components[0].ID != "github.com/acme/widgets" {
		t.Fatalf("components = %+v", m.Components)
	}
	if len(m.Orphans) != 1 || m.Orphans[0].ID != "github.com/acme/gadgets" ||
		filepath.Base(m.Orphans[0].Path) != "gadgets" {
		t.Fatalf("orphans = %+v", m.Orphans)
	}
}

func TestScanAttachesDocGraph(t *testing.T) {
	root := t.TempDir()
	widget := filepath.Join(root, "owner", "widget")
	mkWorking(t, widget)
	run(t, widget, "remote", "add", "origin", "git@github.com:owner/widget.git")
	commitSidecar(t, widget, "name=\"widget\"\nsummary=\"a widget\"\n")

	var gotRef string
	fake := func(repoPath, ref string) ([]byte, error) {
		gotRef = ref
		return []byte(schemaV1WithDocs), nil
	}
	m, err := Scan([]string{root}, Options{Node: "n", DocGraph: fake})
	if err != nil {
		t.Fatal(err)
	}
	if gotRef != "HEAD" {
		t.Fatalf("docgraph should be called with the resolved ref; got %q, want %q", gotRef, "HEAD")
	}
	if len(m.Components) != 1 {
		t.Fatalf("want 1 component, got %d", len(m.Components))
	}
	c := m.Components[0]
	if c.DocGraph == nil || c.DocGraph.DocCount != 3 {
		t.Fatalf("digest not attached: %+v", c.DocGraph)
	}
}

func TestScanDocGraphErrorIsNonFatal(t *testing.T) {
	root := t.TempDir()
	widget := filepath.Join(root, "owner", "widget")
	mkWorking(t, widget)
	run(t, widget, "remote", "add", "origin", "git@github.com:owner/widget.git")
	commitSidecar(t, widget, "name=\"widget\"\nsummary=\"a widget\"\n")

	boom := func(repoPath, ref string) ([]byte, error) { return nil, errDocGraphNotInstalled }
	m, err := Scan([]string{root}, Options{Node: "n", DocGraph: boom})
	if err != nil {
		t.Fatalf("docgraph failure must not fail the scan: %v", err)
	}
	if len(m.Components) != 1 || m.Components[0].DocGraph != nil {
		t.Fatalf("failed docgraph → component with no digest; got %+v", m.Components)
	}
}

// A docgraph run that fails, or output that won't parse, warns naming the repo:
// a missing digest otherwise reads as a repo with no doc rot.
func TestScanDocGraphFailureWarns(t *testing.T) {
	var warned strings.Builder
	stderr = &warned
	defer func() { stderr = os.Stderr }()
	root := t.TempDir()
	widget := filepath.Join(root, "owner", "widget")
	mkWorking(t, widget)
	run(t, widget, "remote", "add", "origin", "git@github.com:owner/widget.git")
	commitSidecar(t, widget, "name=\"widget\"\nsummary=\"a widget\"\n")
	failed := func(repoPath, ref string) ([]byte, error) { return nil, errors.New("exit status 2") }
	if _, err := Scan([]string{root}, Options{Node: "n", DocGraph: failed}); err != nil {
		t.Fatal(err)
	}
	garbled := func(repoPath, ref string) ([]byte, error) { return []byte("not json"), nil }
	if _, err := Scan([]string{root}, Options{Node: "n", DocGraph: garbled}); err != nil {
		t.Fatal(err)
	}
	got := warned.String()
	if !strings.Contains(got, "widget: no doc-graph: exit status 2") || !strings.Contains(got, "widget: unreadable docgraph output") {
		t.Fatalf("want both warnings naming the repo, got:\n%s", got)
	}
}

func TestScanBareRepoGetsDocGraph(t *testing.T) {
	root := t.TempDir()

	// Build a working repo with a committed sidecar, then bare-clone it into root.
	src := filepath.Join(t.TempDir(), "src")
	mkWorking(t, src)
	run(t, src, "remote", "add", "origin", "git@github.com:acme/widget.git")
	commitSidecar(t, src, "name=\"widget\"\nsummary=\"w\"\n")

	bare := filepath.Join(root, "acme", "widget.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, "", "clone", "--bare", src, bare) // dir="" -> git runs in process cwd; src/bare are absolute

	fake := func(repoPath, ref string) ([]byte, error) { return []byte(schemaV1WithDocs), nil }
	m, err := Scan([]string{root}, Options{Node: "n", DocGraph: fake})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Components) != 1 {
		t.Fatalf("want 1 component from the bare repo, got %d", len(m.Components))
	}
	if m.Components[0].DocGraph == nil || m.Components[0].DocGraph.DocCount != 3 {
		t.Fatalf("bare repo must get a digest, got %+v", m.Components[0].DocGraph)
	}
}

func TestScanRefPrefersBranchWithHEADFallback(t *testing.T) {
	root := t.TempDir()

	// Repo A: mycelium.toml exists ONLY on dev; the default branch (main) has none.
	a := filepath.Join(root, "acme", "onlydev")
	if err := os.MkdirAll(a, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, a, "init", "-q", "-b", "main")
	run(t, a, "remote", "add", "origin", "git@github.com:acme/onlydev.git")
	run(t, a, "-c", "user.email=t@t", "-c", "user.name=t", "commit", "-q", "--allow-empty", "-m", "init")
	run(t, a, "checkout", "-q", "-b", "dev")
	commitSidecar(t, a, "name=\"onlydev\"\nsummary=\"d\"\n")
	run(t, a, "checkout", "-q", "main") // leave HEAD on main (no sidecar)

	// Repo B: mycelium.toml on main only, no dev branch — --ref dev must fall back to HEAD.
	b := filepath.Join(root, "acme", "onlymain")
	if err := os.MkdirAll(b, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, b, "init", "-q", "-b", "main")
	run(t, b, "remote", "add", "origin", "git@github.com:acme/onlymain.git")
	commitSidecar(t, b, "name=\"onlymain\"\nsummary=\"m\"\n")

	// With Ref="dev": A is read from dev (found); B has no dev, falls back to HEAD (found).
	m, err := Scan([]string{root}, Options{
		Node: "test", Source: "local", Now: "t",
		FallbackHost: "git.example.com", Ref: "dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, c := range m.Components {
		got[c.Name] = true
	}
	if !got["onlydev"] || !got["onlymain"] {
		t.Fatalf("ref=dev: want onlydev+onlymain, got components=%+v orphans=%v", m.Components, m.Orphans)
	}

	// Without Ref: A is an orphan (main has no sidecar); B still found via HEAD.
	m2, err := Scan([]string{root}, Options{
		Node: "test", Source: "local", Now: "t", FallbackHost: "git.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	got2 := map[string]bool{}
	for _, c := range m2.Components {
		got2[c.Name] = true
	}
	if got2["onlydev"] {
		t.Fatalf("no ref: onlydev should be orphan (main has no sidecar), got %+v", m2.Components)
	}
	if !got2["onlymain"] {
		t.Fatalf("no ref: onlymain should be found via HEAD, got %+v", m2.Components)
	}
}

// A broken sidecar in one repo must not fail the node's scan: the repo is
// recorded as invalid (with no node-local path in its error) and every other
// repo is still scanned.
func TestScanRecordsInvalidSidecarAndContinues(t *testing.T) {
	root := t.TempDir()
	good := filepath.Join(root, "acme", "good")
	mkWorking(t, good)
	run(t, good, "remote", "add", "origin", "git@github.com:acme/good.git")
	commitSidecar(t, good, "name=\"good\"\nsummary=\"fine\"\n")

	nosummary := filepath.Join(root, "acme", "nosummary")
	mkWorking(t, nosummary)
	run(t, nosummary, "remote", "add", "origin", "git@github.com:acme/nosummary.git")
	commitSidecar(t, nosummary, "name=\"nosummary\"\n")

	badtoml := filepath.Join(root, "acme", "badtoml")
	mkWorking(t, badtoml)
	run(t, badtoml, "remote", "add", "origin", "git@github.com:acme/badtoml.git")
	commitSidecar(t, badtoml, "name = = \"x\"\n")

	m, err := Scan([]string{root}, Options{Node: "n", DocGraph: func(string, string) ([]byte, error) { return nil, errDocGraphNotInstalled }})
	if err != nil {
		t.Fatalf("a broken sidecar failed the whole scan: %v", err)
	}
	if len(m.Components) != 1 || m.Components[0].ID != "github.com/acme/good" {
		t.Fatalf("components = %+v, want only good", m.Components)
	}
	got := map[string]graph.InvalidSidecar{}
	for _, inv := range m.InvalidSidecars {
		got[inv.ID] = inv
	}
	if len(got) != 2 {
		t.Fatalf("invalid = %+v, want nosummary and badtoml", m.InvalidSidecars)
	}
	if inv := got["github.com/acme/nosummary"]; !strings.Contains(inv.Error, "summary") || inv.Path != nosummary {
		t.Errorf("nosummary = %+v", inv)
	}
	if inv := got["github.com/acme/badtoml"]; !strings.Contains(inv.Error, "parse sidecar") {
		t.Errorf("badtoml = %+v", inv)
	}
	for _, inv := range m.InvalidSidecars {
		if strings.Contains(inv.Error, root) {
			t.Errorf("error leaks a node-local path: %q", inv.Error)
		}
	}
}

// A repo git refuses to open (dubious ownership: a store owned by another user,
// such as a forge's git user) is an invalid sidecar carrying git's reason, never
// an orphan, which would tell the fleet to add a mycelium.toml that exists.
func TestScanUnreadableRepoIsInvalidNotOrphan(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "acme", "owned")
	mkWorking(t, dir)
	commitSidecar(t, dir, "name=\"owned\"\nsummary=\"s\"\n")

	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	m, err := Scan([]string{root}, Options{Node: "n", FallbackHost: "git.example.com", DocGraph: func(string, string) ([]byte, error) { return nil, errDocGraphNotInstalled }})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(m.Orphans) != 0 || len(m.Components) != 0 {
		t.Fatalf("orphans = %+v, components = %+v; want neither", m.Orphans, m.Components)
	}
	if len(m.InvalidSidecars) != 1 {
		t.Fatalf("invalid = %+v, want the unreadable repo", m.InvalidSidecars)
	}
	inv := m.InvalidSidecars[0]
	if !strings.Contains(inv.Error, "dubious ownership") {
		t.Errorf("error = %q, want git's reason", inv.Error)
	}
	resolved, _ := filepath.EvalSymlinks(root)
	if strings.Contains(inv.Error, root) || strings.Contains(inv.Error, resolved) {
		t.Errorf("error leaks a node-local path: %q", inv.Error)
	}
}
