package cmd

import (
	"errors"
	"net/url"
	"strconv"
	"time"

	"github.com/ConfabulousDev/confab/pkg/config"
	confabhttp "github.com/ConfabulousDev/confab/pkg/http"
	pkgsync "github.com/ConfabulousDev/confab/pkg/sync"
	"github.com/ConfabulousDev/confab/pkg/utils"
)

// ownedSession is one row of GET /api/v1/sessions/owned (confab-web e6e0).
type ownedSession struct {
	ID             string    `json:"id"`
	ExternalID     string    `json:"external_id"`
	Provider       string    `json:"provider"`
	Title          *string   `json:"title"` // null when the backend has no title
	LastActivityAt time.Time `json:"last_activity_at"`
}

// ownedSessionsPage is one page of GET /api/v1/sessions/owned. NextCursor is
// present only when HasMore is true.
type ownedSessionsPage struct {
	Sessions   []ownedSession `json:"sessions"`
	HasMore    bool           `json:"has_more"`
	NextCursor string         `json:"next_cursor"`
}

// ownedSessionsPageLimit is the page size list asks for: the endpoint's
// maximum (it rejects anything outside 1–500 with a 400), so a full listing
// takes as few requests as possible.
const ownedSessionsPageLimit = 500

// errSessionListUnsupported means the backend lacks GET /api/v1/sessions/owned:
// its capabilities endpoint is missing (404, an older backend) or does not set
// session_list.
var errSessionListUnsupported = errors.New("backend does not support session listing")

// fetchOwnedSessions returns every session the default backend holds for the
// logged-in user, newest activity first, following next_cursor until the last
// page. providerName ("" for all) and since (zero for no lower bound;
// inclusive) are passed to the backend as filters. It probes the session_list
// capability first and returns errSessionListUnsupported when it is absent.
func fetchOwnedSessions(providerName string, since time.Time) ([]ownedSession, error) {
	cfg, err := config.EnsureAuthenticatedFor(config.Binding{IsDefault: true})
	if err != nil {
		return nil, err
	}

	capsClient, err := pkgsync.NewClient(cfg)
	if err != nil {
		return nil, err
	}
	caps, err := capsClient.Capabilities()
	if errors.Is(err, confabhttp.ErrSessionNotFound) {
		return nil, errSessionListUnsupported
	}
	if err != nil {
		return nil, err
	}
	if !caps.SessionList {
		return nil, errSessionListUnsupported
	}

	client, err := confabhttp.NewClient(cfg, utils.DefaultHTTPTimeout)
	if err != nil {
		return nil, err
	}

	q := url.Values{}
	q.Set("limit", strconv.Itoa(ownedSessionsPageLimit))
	if providerName != "" {
		q.Set("provider", providerName)
	}
	if !since.IsZero() {
		q.Set("since", since.UTC().Format(time.RFC3339))
	}

	var all []ownedSession
	seen := map[string]bool{}
	for {
		var page ownedSessionsPage
		if err := client.Get("/api/v1/sessions/owned?"+q.Encode(), &page); err != nil {
			return nil, err
		}
		all = append(all, page.Sessions...)
		if !page.HasMore {
			return all, nil
		}
		// Guard against a backend that would keep list paging forever.
		if page.NextCursor == "" {
			return nil, errors.New("backend reported more sessions but sent no next_cursor")
		}
		if seen[page.NextCursor] {
			return nil, errors.New("backend repeated a pagination cursor")
		}
		seen[page.NextCursor] = true
		q.Set("cursor", page.NextCursor)
	}
}
