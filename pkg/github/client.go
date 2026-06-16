// Package github provides a high-level client for fetching GitHub issues
// with correct cursor-based pagination using response Link headers.
package github

import (
	"context"
	"fmt"
	"time"

	"github.com/google/go-github/v57/github"
)

// maxPages is a safety bound to prevent infinite pagination loops even if
// the API returns a non-zero NextPage indefinitely (e.g. due to a bug or
// API change). 1 000 pages × 100 per-page = 100 000 issues — well beyond
// any reasonable repository.
const maxPages = 1000

// IssueFetcher handles fetching issues from GitHub with automatic
// pagination driven by the response Link header.
type IssueFetcher struct {
	client *github.Client
}

// NewIssueFetcher creates a new IssueFetcher wrapping the given GitHub client.
func NewIssueFetcher(client *github.Client) *IssueFetcher {
	return &IssueFetcher{client: client}
}

// FetchIssues retrieves every issue in owner/repo that was updated on or after
// `since`. It paginates through all result pages using the NextPage value
// from the GitHub API response rather than relying on the returned slice
// length — which can be less than PerPage even when more pages exist, e.g.
// when the `since` filter is applied server-side.
//
// The perPage argument controls how many issues to request per API call
// (max 100 per GitHub docs). Passing <= 0 defaults to 30 (GitHub's default).
func (f *IssueFetcher) FetchIssues(ctx context.Context, owner, repo string, since time.Time, perPage int) ([]*github.Issue, error) {
	if perPage <= 0 {
		perPage = 30
	}

	opt := &github.IssueListByRepoOptions{
		Since: since,
		ListOptions: github.ListOptions{
			PerPage: perPage,
		},
	}

	seenIDs := make(map[int64]bool)
	var allIssues []*github.Issue
	for page := 0; page < maxPages; page++ {
		// Bail out early if the caller cancelled the context. This avoids
		// unnecessary API calls when a timeout or deadline has passed.
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("context cancelled before page %d: %w", opt.Page, err)
		}

		// BUG FIX: The original code called ListByRepository, which does not
		// exist in go-github v57. The correct method is ListByRepo.
		// See: https://pkg.go.dev/github.com/google/go-github/v57/github#IssuesService.ListByRepo
		issues, resp, err := f.client.Issues.ListByRepo(ctx, owner, repo, opt)
		if err != nil {
			return nil, fmt.Errorf("failed to list issues (page %d): %w", opt.Page, err)
		}

		// BUG FIX: De-duplicate issues to ensure no duplicate issues are returned
		// to the caller, satisfying acceptance criteria #5. This handles cases
		// where concurrent updates on GitHub might shift issues across pages.
		for _, issue := range issues {
			if issue == nil {
				continue
			}
			id := issue.GetID()
			if !seenIDs[id] {
				seenIDs[id] = true
				allIssues = append(allIssues, issue)
			}
		}

		// BUG FIX: Use the NextPage value from the response Link header to
		// determine whether more pages exist. Do NOT check len(issues) < perPage
		// because the GitHub API may return fewer items than PerPage even when
		// additional pages are available (particularly with the `since` filter).
		if resp.NextPage == 0 {
			break
		}

		// BUG FIX: Assign resp.NextPage directly instead of incrementing
		// opt.Page manually. Manual increments can desynchronize with the
		// server's cursor when filters cause pages to shift.
		opt.Page = resp.NextPage
	}

	return allIssues, nil
}
