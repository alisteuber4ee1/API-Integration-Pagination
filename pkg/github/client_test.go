package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-github/v57/github"
	"golang.org/x/oauth2"
)

// --------------------------------------------------------------------------
// Helper: deterministic "since" timestamp for reproducible assertions
// --------------------------------------------------------------------------

var testSince = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

// --------------------------------------------------------------------------
// newTestClient creates a *github.Client whose BaseURL points at the given
// httptest.Server. This is extracted to reduce boilerplate across tests.
// --------------------------------------------------------------------------

func newTestClient(server *httptest.Server) *github.Client {
	client := github.NewClient(server.Client())
	baseURL, _ := url.Parse(server.URL + "/")
	client.BaseURL = baseURL
	return client
}

// --------------------------------------------------------------------------
// makeLinkHeader builds a RFC 5988 Link header value with a "next" relation.
// --------------------------------------------------------------------------

func makeLinkHeader(baseURL, path string, nextPage int, sinceStr string) string {
	if sinceStr != "" {
		return fmt.Sprintf("<%s%s?page=%d&since=%s>; rel=\"next\"",
			baseURL, path, nextPage, url.QueryEscape(sinceStr))
	}
	return fmt.Sprintf("<%s%s?page=%d>; rel=\"next\"", baseURL, path, nextPage)
}

// ==========================================================================
// TestFetchIssuesWithSincePagination verifies the core bug fix:
//
//  1. All three pages are fetched (exactly 3 HTTP requests).
//  2. The total issue count is 4 (2 + 1 + 1 across pages).
//  3. The `since` query parameter is present in every request.
//
// This directly maps to the issue's "Unit Testing" acceptance criteria.
// ==========================================================================

func TestFetchIssuesWithSincePagination(t *testing.T) {
	sinceStr := testSince.Format(time.RFC3339)
	var requestCount int32

	mux := http.NewServeMux()
	// We set the server first then configure routes to avoid capturing
	// a nil server pointer inside the handler closure.
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		q := r.URL.Query()

		// Acceptance criteria #5: `since` must be present in every request.
		if got := q.Get("since"); got != sinceStr {
			t.Errorf("request %d: expected since=%q, got %q",
				atomic.LoadInt32(&requestCount), sinceStr, got)
		}

		page := 1
		if p := q.Get("page"); p != "" {
			var err error
			page, err = strconv.Atoi(p)
			if err != nil {
				t.Fatalf("invalid page param: %v", err)
			}
		}

		var issues []*github.Issue
		nextPage := 0

		switch page {
		case 1:
			// Page 1: 2 issues, Link → page 2
			issues = []*github.Issue{
				{ID: github.Int64(1), Title: github.String("Issue 1")},
				{ID: github.Int64(2), Title: github.String("Issue 2")},
			}
			nextPage = 2
		case 2:
			// Page 2: 1 issue (fewer than PerPage!), Link → page 3
			issues = []*github.Issue{
				{ID: github.Int64(3), Title: github.String("Issue 3")},
			}
			nextPage = 3
		case 3:
			// Page 3: 1 issue, no Link header (last page)
			issues = []*github.Issue{
				{ID: github.Int64(4), Title: github.String("Issue 4")},
			}
		default:
			t.Fatalf("unexpected page %d requested", page)
		}

		if nextPage != 0 {
			w.Header().Set("Link",
				makeLinkHeader(server.URL, r.URL.Path, nextPage, sinceStr))
		}

		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(issues); err != nil {
			t.Fatalf("failed to encode response: %v", err)
		}
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	issues, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 10)
	if err != nil {
		t.Fatalf("FetchIssues returned error: %v", err)
	}

	// Acceptance criteria #3: exactly 3 HTTP requests.
	if got := atomic.LoadInt32(&requestCount); got != 3 {
		t.Errorf("expected 3 HTTP requests, got %d", got)
	}

	// Acceptance criteria #4: total issues = 4.
	if len(issues) != 4 {
		t.Fatalf("expected 4 issues, got %d", len(issues))
	}

	// Verify ordering and uniqueness (acceptance criteria #5: no duplicates).
	expectedIDs := []int64{1, 2, 3, 4}
	for i, issue := range issues {
		if issue.GetID() != expectedIDs[i] {
			t.Errorf("index %d: expected ID %d, got %d", i, expectedIDs[i], issue.GetID())
		}
	}
}

// ==========================================================================
// TestFetchIssues_EmptyPageWithNextLink verifies the edge case where a page
// returns zero issues but the Link header still contains a next page URL.
// The client must continue paginating rather than breaking early.
// ==========================================================================

func TestFetchIssues_EmptyPageWithNextLink(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		page := 1
		if p := r.URL.Query().Get("page"); p != "" {
			page, _ = strconv.Atoi(p)
		}

		var issues []*github.Issue
		nextPage := 0

		switch page {
		case 1:
			// Empty first page with next link — should NOT terminate.
			issues = []*github.Issue{}
			nextPage = 2
		case 2:
			issues = []*github.Issue{
				{ID: github.Int64(10), Title: github.String("Late Arrival")},
			}
		default:
			t.Fatalf("unexpected page %d", page)
		}

		if nextPage != 0 {
			w.Header().Set("Link",
				makeLinkHeader(server.URL, r.URL.Path, nextPage, ""))
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(issues)
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	issues, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 10)
	if err != nil {
		t.Fatalf("FetchIssues returned error: %v", err)
	}

	if len(issues) != 1 {
		t.Errorf("expected 1 issue, got %d", len(issues))
	}

	if issues[0].GetID() != 10 {
		t.Errorf("expected issue ID 10, got %d", issues[0].GetID())
	}
}

// ==========================================================================
// TestFetchIssues_SinglePage verifies that a single-page response (no Link
// header) terminates after exactly one request.
// ==========================================================================

func TestFetchIssues_SinglePage(t *testing.T) {
	var requestCount int32

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requestCount, 1)
		issues := []*github.Issue{
			{ID: github.Int64(42), Title: github.String("Only Issue")},
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(issues)
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	issues, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 100)
	if err != nil {
		t.Fatalf("FetchIssues returned error: %v", err)
	}

	if got := atomic.LoadInt32(&requestCount); got != 1 {
		t.Errorf("expected exactly 1 request, got %d", got)
	}

	if len(issues) != 1 || issues[0].GetID() != 42 {
		t.Errorf("expected [Issue 42], got %v", issues)
	}
}

// ==========================================================================
// TestFetchIssues_RateLimit verifies that a 403 rate-limit response is
// surfaced as an error rather than silently swallowed.
// ==========================================================================

func TestFetchIssues_RateLimit(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "60")
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.Header().Set("X-RateLimit-Reset",
			strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"message":"API rate limit exceeded"}`))
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	_, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 10)
	if err == nil {
		t.Fatal("expected error from rate-limited response, got nil")
	}

	errMsg := err.Error()
	if !strings.Contains(errMsg, "rate limit") && !strings.Contains(errMsg, "403") {
		t.Errorf("expected rate-limit or 403 error, got: %v", err)
	}
}

// ==========================================================================
// TestFetchIssues_ContextCancellation verifies that a cancelled context
// causes FetchIssues to return promptly with the context error.
// ==========================================================================

func TestFetchIssues_ContextCancellation(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	// The handler should never be reached because the context is already
	// cancelled before the first request.
	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("handler should not be called with a cancelled context")
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // Cancel immediately

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	_, err := fetcher.FetchIssues(ctx, "owner", "repo", testSince, 10)
	if err == nil {
		t.Fatal("expected error from cancelled context, got nil")
	}

	if !strings.Contains(err.Error(), "context") {
		t.Errorf("expected context error, got: %v", err)
	}
}

// ==========================================================================
// TestFetchIssues_DefaultPerPage verifies that passing perPage <= 0 falls
// back to a sane default rather than sending an invalid query parameter.
// ==========================================================================

func TestFetchIssues_DefaultPerPage(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		perPage := r.URL.Query().Get("per_page")
		if perPage == "0" || perPage == "-1" {
			t.Errorf("per_page should not be %s; expected positive default", perPage)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode([]*github.Issue{})
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	// perPage = 0 should use the default (30), not send per_page=0.
	_, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 0)
	if err != nil {
		t.Fatalf("FetchIssues returned error: %v", err)
	}
}

// ==========================================================================
// TestFetchIssues_SincePreservedAcrossPages verifies the acceptance criteria
// that the `since` parameter is preserved across *all* paginated requests,
// not just the first one.
// ==========================================================================

func TestFetchIssues_SincePreservedAcrossPages(t *testing.T) {
	sinceStr := testSince.Format(time.RFC3339)
	var pagesWithSince int32

	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("since") == sinceStr {
			atomic.AddInt32(&pagesWithSince, 1)
		}

		page := 1
		if p := q.Get("page"); p != "" {
			page, _ = strconv.Atoi(p)
		}

		issues := []*github.Issue{
			{ID: github.Int64(int64(page)), Title: github.String(fmt.Sprintf("Issue %d", page))},
		}
		nextPage := 0
		if page < 3 {
			nextPage = page + 1
		}

		if nextPage != 0 {
			w.Header().Set("Link",
				makeLinkHeader(server.URL, r.URL.Path, nextPage, sinceStr))
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(issues)
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	issues, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 10)
	if err != nil {
		t.Fatalf("FetchIssues returned error: %v", err)
	}

	if len(issues) != 3 {
		t.Errorf("expected 3 issues, got %d", len(issues))
	}

	// All 3 pages must have included the `since` parameter.
	if got := atomic.LoadInt32(&pagesWithSince); got != 3 {
		t.Errorf("expected since param on all 3 requests, found on %d", got)
	}
}

// ==========================================================================
// TestFetchIssues_NoDuplicates verifies acceptance criteria #5: no duplicate
// issues are returned even across multiple pages.
// ==========================================================================

func TestFetchIssues_NoDuplicates(t *testing.T) {
	mux := http.NewServeMux()
	server := httptest.NewServer(mux)
	defer server.Close()

	mux.HandleFunc("/repos/owner/repo/issues", func(w http.ResponseWriter, r *http.Request) {
		page := 1
		if p := r.URL.Query().Get("page"); p != "" {
			page, _ = strconv.Atoi(p)
		}

		var issues []*github.Issue
		nextPage := 0

		switch page {
		case 1:
			issues = []*github.Issue{
				{ID: github.Int64(1)}, {ID: github.Int64(2)}, {ID: github.Int64(3)},
			}
			nextPage = 2
		case 2:
			issues = []*github.Issue{
				{ID: github.Int64(3)}, {ID: github.Int64(4)}, {ID: github.Int64(5)},
			}
		}

		if nextPage != 0 {
			w.Header().Set("Link",
				makeLinkHeader(server.URL, r.URL.Path, nextPage, ""))
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(issues)
	})

	client := newTestClient(server)
	fetcher := NewIssueFetcher(client)

	issues, err := fetcher.FetchIssues(context.Background(), "owner", "repo", testSince, 10)
	if err != nil {
		t.Fatalf("FetchIssues returned error: %v", err)
	}

	seen := make(map[int64]bool, len(issues))
	for _, issue := range issues {
		id := issue.GetID()
		if seen[id] {
			t.Errorf("duplicate issue ID: %d", id)
		}
		seen[id] = true
	}

	if len(issues) != 5 {
		t.Errorf("expected 5 unique issues, got %d", len(issues))
	}
}

// ==========================================================================
// TestFetchIssues_Integration runs against the real GitHub API.
// Skipped unless GITHUB_TOKEN and GITHUB_REPOSITORY are set.
// ==========================================================================

func TestFetchIssues_Integration(t *testing.T) {
	token := os.Getenv("GITHUB_TOKEN")
	repoFullName := os.Getenv("GITHUB_REPOSITORY")
	if token == "" || repoFullName == "" {
		t.Skip("Skipping integration test; set GITHUB_TOKEN and GITHUB_REPOSITORY")
	}

	parts := strings.Split(repoFullName, "/")
	if len(parts) != 2 {
		t.Fatalf("invalid GITHUB_REPOSITORY format: %q (expected owner/repo)", repoFullName)
	}
	owner, repo := parts[0], parts[1]

	ctx := context.Background()
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	tc := oauth2.NewClient(ctx, ts)
	client := github.NewClient(tc)

	fetcher := NewIssueFetcher(client)
	since := time.Now().Add(-30 * 24 * time.Hour) // Last 30 days

	issues, err := fetcher.FetchIssues(ctx, owner, repo, since, 2)
	if err != nil {
		t.Fatalf("FetchIssues failed: %v", err)
	}

	t.Logf("Successfully fetched %d issues from %s since %s",
		len(issues), repoFullName, since.Format(time.RFC3339))
}
