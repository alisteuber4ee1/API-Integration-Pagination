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
func (f *IssueFetcher) FetchIssues(ctx context.Context, owner, repo string, since time.Time, perPage int) ([]*github.Issue, error) {
	opt := &github.IssueListByRepoOptions{
		Since: since,
		ListOptions: github.ListOptions{
			PerPage: perPage,
		},
	}

	var allIssues []*github.Issue
	seenIssues := make(map[string]struct{})
	for {
		issues, resp, err := f.client.Issues.ListByRepo(ctx, owner, repo, opt)
		if err != nil {
			return nil, fmt.Errorf("failed to list issues: %w", err)
		}
		for _, issue := range issues {
			key := issueDedupKey(issue)
			if key == "" {
				allIssues = append(allIssues, issue)
				continue
			}
			if _, ok := seenIssues[key]; ok {
				continue
			}
			seenIssues[key] = struct{}{}
			allIssues = append(allIssues, issue)
		}
		if resp.NextPage == 0 {
			break
		}
		opt.Page = resp.NextPage
	}
	return allIssues, nil
}

func issueDedupKey(issue *github.Issue) string {
	if issue == nil {
		return ""
	}
	if id := issue.GetID(); id != 0 {
		return fmt.Sprintf("id:%d", id)
	}
	if nodeID := issue.GetNodeID(); nodeID != "" {
		return "node:" + nodeID
	}
	if url := issue.GetURL(); url != "" {
		return "url:" + url
	}
	if number := issue.GetNumber(); number != 0 {
		return fmt.Sprintf("number:%d", number)
	}
	return ""
}
