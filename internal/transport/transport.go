package transport

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lockyc/mycelium/internal/atomicfile"
	"github.com/lockyc/mycelium/internal/graph"
)

const ManifestPath = "/manifests"

// maxManifestBytes caps an ingest request body so an oversized (or streamed)
// POST can't exhaust hub memory. Manifests are small; 32 MiB is generous.
const maxManifestBytes = 32 << 20

// pushClient bounds a push end to end. The hub rebuilds synchronously before it
// replies, so the bound is generous; it exists so a stalled hub fails the
// scheduled scan instead of hanging it while later runs queue behind.
var pushClient = &http.Client{Timeout: 2 * time.Minute}

func Push(hubURL, token string, m graph.Manifest) error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(hubURL, "/")+ManifestPath, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := pushClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		// The hub's body names the reason (missing node id, unauthorized, rebuild failed).
		reason, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		if msg := strings.TrimSpace(string(reason)); msg != "" {
			return fmt.Errorf("push to hub: %s: %s", resp.Status, msg)
		}
		return fmt.Errorf("push to hub: %s", resp.Status)
	}
	return nil
}

// IngestLog is where the hub writes one line per push it receives, so the hub's
// own log shows whether a node's pushes arrive, are refused or fail to store.
var IngestLog io.Writer = os.Stderr

func IngestHandler(manifestsDir, token string, onIngest func() error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		node := "-"
		// fail answers the push and logs it; err, when set, is logged and never sent.
		// The token is never logged.
		fail := func(status int, msg string, err error) {
			line := fmt.Sprintf("ingest: node=%s status=%d %s", node, status, msg)
			if err != nil {
				line += ": " + err.Error()
			}
			fmt.Fprintln(IngestLog, line)
			http.Error(w, msg, status)
		}
		if r.Method != http.MethodPost {
			fail(http.StatusMethodNotAllowed, "method not allowed", nil)
			return
		}
		if token != "" {
			// constant-time compare so a matching request can't be found by timing.
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
				fail(http.StatusUnauthorized, "unauthorized", nil)
				return
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxManifestBytes)
		var m graph.Manifest
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			fail(http.StatusBadRequest, "bad manifest json", err)
			return
		}
		if strings.TrimSpace(m.Node) == "" {
			fail(http.StatusBadRequest, "manifest missing node id", nil)
			return
		}
		node = fmt.Sprintf("%q", m.Node)
		if strings.ContainsAny(m.Node, `/\`) || m.Node == "." || m.Node == ".." {
			fail(http.StatusBadRequest, "invalid node id", nil)
			return
		}
		data, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			fail(http.StatusInternalServerError, "encode", err)
			return
		}
		if err := os.MkdirAll(manifestsDir, 0o755); err != nil {
			fail(http.StatusInternalServerError, "store", err)
			return
		}
		// node-keyed: a re-push from the same node replaces its contribution.
		// Write to a temp file and rename so a concurrent rebuild can never read a
		// half-written manifest (loadManifests reads every *.json on each rebuild).
		if err := atomicfile.WriteFile(filepath.Join(manifestsDir, m.Node+".json"), data, 0o644); err != nil {
			fail(http.StatusInternalServerError, "store", err)
			return
		}
		if onIngest != nil {
			if err := onIngest(); err != nil {
				fail(http.StatusInternalServerError, "rebuild failed", err)
				return
			}
		}
		fmt.Fprintf(IngestLog, "ingest: node=%s status=200 components=%d\n", node, len(m.Components))
		w.WriteHeader(http.StatusOK)
	})
}
