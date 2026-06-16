package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	ghclient "github.com/alisteuber4ee1/API-Integration-Pagination/pkg/github"
	"github.com/google/go-github/v57/github"
	"golang.org/x/oauth2"
)

func main() {
	fmt.Println("Hello, Bounty Hunter!")

	token := os.Getenv("GITHUB_TOKEN")
	if token == "" {
		fmt.Println("GITHUB_TOKEN not set, skipping demo run.")
		return
	}

	// Use an authenticated client to avoid hitting the unauthenticated
	// rate limit (60 req/h) and to access private repositories.
	ctx := context.Background()
	ts := oauth2.StaticTokenSource(&oauth2.Token{AccessToken: token})
	tc := oauth2.NewClient(ctx, ts)
	client := github.NewClient(tc)

	fetcher := ghclient.NewIssueFetcher(client)
	since := time.Now().Add(-7 * 24 * time.Hour)

	issues, err := fetcher.FetchIssues(ctx, "google", "go-github", since, 10)
	if err != nil {
		log.Fatalf("Error: %v", err)
	}

	fmt.Printf("Fetched %d issues from google/go-github (since %s)\n",
		len(issues), since.Format(time.RFC3339))
}
