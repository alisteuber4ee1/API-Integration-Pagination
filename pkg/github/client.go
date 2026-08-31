package github

import (
	"context"
	"fmt"
	"time"

	"github.com/google/go-github/v57/github"
)

// IssueFetcher handles fetching issues from GitHub.
type IssueFetcher struct {
	client *github.Client
}

// NewIssueFetcher creates a new IssueFetcher.
func NewIssueFetcher(client *github.Client) *IssueFetcher {
	return &IssueFetcher{client: client}
}

// FetchIssues retrieves all issues for a repository updated since a specific time.
// It handles pagination using response metadata and deduplicates issues by their ID.
func (f *IssueFetcher) FetchIssues(ctx context.Context, owner, repo string, since time.Time, perPage int) ([]*github.Issue, error) {
	if f.client == nil {
		return nil, fmt.Errorf("github client is nil")
	}

	opt := &github.IssueListByRepoOptions{
		Since: since,
		ListOptions: github.ListOptions{
			PerPage: perPage,
		},
	}

	var allIssues []*github.Issue
	seenIDs := make(map[int64]struct{})
	visitedPages := make(map[int]struct{})

	for {
		// Prevent infinite loops if API repeatedly returns the same next page
		currentPage := opt.Page
		if currentPage == 0 {
			currentPage = 1
		}
		if _, visited := visitedPages[currentPage]; visited {
			break
		}
		visitedPages[currentPage] = struct{}{}

		issues, resp, err := f.client.Issues.ListByRepo(ctx, owner, repo, opt)
		if err != nil {
			return nil, fmt.Errorf("failed to list issues: %w", err)
		}

		for _, issue := range issues {
			if issue == nil {
				continue
			}
			id := issue.GetID()
			if id != 0 {
				if _, exists := seenIDs[id]; exists {
					continue
				}
				seenIDs[id] = struct{}{}
			}
			allIssues = append(allIssues, issue)
		}

		if resp == nil || resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}

	return allIssues, nil
}

