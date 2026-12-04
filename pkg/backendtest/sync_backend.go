package backendtest

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// SyncBackend is a mock of the backend's sync API (init, chunk, event,
// capabilities and session summary), shared by the pkg/sync and pkg/daemon
// tests. Serve it with httptest.NewServer.
//
// It records each request's decompressed JSON body as raw bytes rather than
// decoding it into pkg/sync's request types: pkg/sync's own tests import
// this package, so importing pkg/sync here would be a cycle. Each suite
// decodes the bodies into its types with Decode.
//
// The response knobs are plain fields: set them before the request that
// should observe them. Recorded requests are safe to read while a daemon is
// still sending.
type SyncBackend struct {
	t testing.TB

	// InitResponse is JSON-encoded as every /api/v1/sync/init response.
	// Keep a typed pointer to it to change the backend's file state between
	// inits.
	InitResponse any
	// Caps is the /api/v1/capabilities body. nil answers 404, like a backend
	// that predates the endpoint.
	Caps any
	// CapsStatus, when non-zero, answers /api/v1/capabilities with this
	// status and no body (a transient probe failure).
	CapsStatus int
	// ChunkStatus, when non-zero, answers /api/v1/sync/chunk with this
	// status and no body. The attempt is still recorded.
	ChunkStatus int
	// FailUntil makes every request answer 503 while the running request
	// count (all endpoints) is at most its value.
	FailUntil atomic.Int32

	requestCount     atomic.Int32
	capsRequestCount atomic.Int32

	mu        sync.Mutex
	inits     [][]byte
	chunks    [][]byte
	events    [][]byte
	summaries []SummaryRequest
}

// SummaryRequest is a recorded PATCH /api/v1/sessions/{external_id}/summary.
type SummaryRequest struct {
	ExternalID string
	Body       []byte
}

// NewSyncBackend returns a SyncBackend that answers init with initResponse.
func NewSyncBackend(t testing.TB, initResponse any) *SyncBackend {
	return &SyncBackend{t: t, InitResponse: initResponse}
}

// RequestCount is the number of requests received so far, on any endpoint.
func (b *SyncBackend) RequestCount() int32 { return b.requestCount.Load() }

// CapsRequestCount is the number of capability probes received so far.
func (b *SyncBackend) CapsRequestCount() int32 { return b.capsRequestCount.Load() }

// InitBodies returns the /api/v1/sync/init request bodies received so far.
func (b *SyncBackend) InitBodies() [][]byte { return b.snapshot(&b.inits) }

// ChunkBodies returns the /api/v1/sync/chunk request bodies received so far,
// including the ones answered with ChunkStatus.
func (b *SyncBackend) ChunkBodies() [][]byte { return b.snapshot(&b.chunks) }

// EventBodies returns the /api/v1/sync/event request bodies received so far.
func (b *SyncBackend) EventBodies() [][]byte { return b.snapshot(&b.events) }

// Summaries returns the session summary updates received so far.
func (b *SyncBackend) Summaries() []SummaryRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]SummaryRequest(nil), b.summaries...)
}

func (b *SyncBackend) snapshot(bodies *[][]byte) [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]byte(nil), *bodies...)
}

func (b *SyncBackend) record(bodies *[][]byte, body []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	*bodies = append(*bodies, body)
}

// Decode unmarshals each body into a T, failing the test on a malformed one.
func Decode[T any](t testing.TB, bodies [][]byte) []T {
	t.Helper()
	out := make([]T, 0, len(bodies))
	for _, body := range bodies {
		var v T
		if err := json.Unmarshal(body, &v); err != nil {
			t.Fatalf("decode recorded request body %s: %v", body, err)
		}
		out = append(out, v)
	}
	return out
}

func (b *SyncBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if count := b.requestCount.Add(1); count <= b.FailUntil.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("Service Unavailable"))
		return
	}

	w.Header().Set("Content-Type", "application/json")

	body, err := ReadRequestBody(r)
	if err != nil {
		b.t.Errorf("Failed to read request body: %v", err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.Method != http.MethodGet && !json.Valid(body) {
		b.t.Errorf("Request to %s %s has an invalid JSON body: %s", r.Method, r.URL.Path, body)
		w.WriteHeader(http.StatusBadRequest)
		return
	}

	switch r.URL.Path {
	case "/api/v1/capabilities":
		b.capsRequestCount.Add(1)
		if b.CapsStatus != 0 {
			w.WriteHeader(b.CapsStatus)
			return
		}
		if b.Caps == nil {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		json.NewEncoder(w).Encode(b.Caps)

	case "/api/v1/sync/init":
		b.record(&b.inits, body)
		json.NewEncoder(w).Encode(b.InitResponse)

	case "/api/v1/sync/chunk":
		b.record(&b.chunks, body)
		if b.ChunkStatus != 0 {
			w.WriteHeader(b.ChunkStatus)
			return
		}
		var chunk struct {
			FirstLine int      `json:"first_line"`
			Lines     []string `json:"lines"`
		}
		json.Unmarshal(body, &chunk)
		json.NewEncoder(w).Encode(map[string]int{
			"last_synced_line": chunk.FirstLine + len(chunk.Lines) - 1,
		})

	case "/api/v1/sync/event":
		b.record(&b.events, body)
		json.NewEncoder(w).Encode(map[string]bool{"success": true})

	default:
		externalID, isSummary := strings.CutPrefix(r.URL.Path, "/api/v1/sessions/")
		externalID, hasSuffix := strings.CutSuffix(externalID, "/summary")
		if r.Method == http.MethodPatch && isSummary && hasSuffix {
			b.mu.Lock()
			b.summaries = append(b.summaries, SummaryRequest{ExternalID: externalID, Body: body})
			b.mu.Unlock()
			json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		b.t.Errorf("Unexpected request to %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
	}
}
