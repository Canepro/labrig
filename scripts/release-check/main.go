// Command release-check keeps a tagged release together with other ready changes.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const query = `query($owner: String!, $name: String!) {
  repository(owner: $owner, name: $name) {
    ref(qualifiedName: "refs/heads/main") { target { oid } }
    pullRequests(first: 100, states: OPEN, baseRefName: "main") {
      pageInfo { hasNextPage }
      nodes {
        number headRefOid isDraft reviewDecision
        labels(first: 100) { nodes { name } pageInfo { hasNextPage } }
        latestOpinionatedReviews(first: 100, writersOnly: true) {
          nodes { state authorCanPushToRepository commit { oid } }
          pageInfo { hasNextPage }
        }
        commits(last: 1) { nodes { commit { oid statusCheckRollup { state } } } }
      }
    }
  }
}`

type page[T any] struct {
	Nodes    []T
	PageInfo struct{ HasNextPage *bool }
}

func (p page[T]) complete() bool {
	return p.Nodes != nil && p.PageInfo.HasNextPage != nil && !*p.PageInfo.HasNextPage
}

type pull struct {
	Number                   int
	HeadRefOID               string
	IsDraft                  *bool
	ReviewDecision           json.RawMessage
	Labels                   page[struct{ Name string }]
	LatestOpinionatedReviews page[struct {
		State                     string
		AuthorCanPushToRepository *bool
		Commit                    json.RawMessage
	}]
	Commits struct {
		Nodes []struct {
			Commit struct {
				OID               string
				StatusCheckRollup json.RawMessage
			}
		}
	}
}

var (
	sha        = regexp.MustCompile("^[0-9a-f]{40}$")
	exception  = regexp.MustCompile(`^(urgent-security|live-fault) #[1-9][0-9]*$`)
	incomplete = errors.New("incomplete GitHub response, check main, open pull requests and token permissions")
)

func (p pull) ready() (bool, error) {
	if p.Number < 1 || p.IsDraft == nil || !sha.MatchString(p.HeadRefOID) || !p.Labels.complete() ||
		!p.LatestOpinionatedReviews.complete() || len(p.Commits.Nodes) != 1 {
		return false, incomplete
	}
	last := p.Commits.Nodes[0].Commit
	var decision string
	var checks *struct{ State string }
	if last.OID != p.HeadRefOID || json.Unmarshal(p.ReviewDecision, &decision) != nil ||
		json.Unmarshal(last.StatusCheckRollup, &checks) != nil {
		return false, incomplete
	}
	switch decision {
	case "CHANGES_REQUESTED", "REVIEW_REQUIRED":
		return false, nil
	case "APPROVED", "": // GitHub returns null when the branch has no review rule.
	default:
		return false, incomplete
	}
	if *p.IsDraft {
		return false, nil
	}
	approved, marked := false, false
	for _, review := range p.LatestOpinionatedReviews.Nodes {
		if review.AuthorCanPushToRepository == nil {
			return false, incomplete
		}
		if !*review.AuthorCanPushToRepository {
			continue
		}
		switch review.State {
		case "CHANGES_REQUESTED":
			return false, nil
		case "APPROVED":
			var commit *struct{ OID string }
			if json.Unmarshal(review.Commit, &commit) != nil || commit != nil && !sha.MatchString(commit.OID) {
				return false, incomplete
			}
			if commit != nil && commit.OID == p.HeadRefOID {
				approved = true
			}
		case "DISMISSED":
		default:
			return false, incomplete
		}
	}
	for _, label := range p.Labels.Nodes {
		if label.Name == "" {
			return false, incomplete
		}
		marked = marked || label.Name == "release-ready"
	}
	if checks == nil {
		return marked, nil
	}
	switch checks.State {
	case "SUCCESS":
		return approved || marked, nil
	case "ERROR", "FAILURE", "PENDING", "EXPECTED":
		return false, nil
	default:
		return false, incomplete
	}
}

func check(data []byte, tag, commit, override string) error {
	var result struct {
		Errors []json.RawMessage
		Data   struct {
			Repository struct {
				Ref          struct{ Target struct{ OID string } }
				PullRequests page[pull]
			}
		}
	}
	if json.Unmarshal(data, &result) != nil || len(result.Errors) != 0 {
		return incomplete
	}
	repo := result.Data.Repository
	main := repo.Ref.Target.OID
	if !strings.HasPrefix(tag, "v") || !sha.MatchString(commit) || !sha.MatchString(main) || !repo.PullRequests.complete() {
		return incomplete
	}
	var holds []error
	if main != commit {
		holds = append(holds, errors.New("release tag does not point to the latest main commit"))
	}
	for _, pr := range repo.PullRequests.Nodes {
		ready, err := pr.ready()
		if err != nil {
			return err
		}
		if ready {
			holds = append(holds, fmt.Errorf("include ready pull request #%d before tagging the release", pr.Number))
		}
	}
	if reason, ok := strings.CutPrefix(override, tag+" "+commit+" "); ok && exception.MatchString(reason) {
		fmt.Println("Release exception:", reason)
		return nil
	}
	return errors.Join(holds...)
}

func run() error {
	owner, name, ok := strings.Cut(os.Getenv("GITHUB_REPOSITORY"), "/")
	if !ok || owner == "" || name == "" {
		return errors.New("expected GITHUB_REPOSITORY in owner/name form")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	head, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return errors.New("cannot determine the checked-out commit")
	}
	data, err := exec.CommandContext(ctx, "gh", "api", "graphql", "-f", "query="+query,
		"-f", "owner="+owner, "-f", "name="+name).Output()
	if err != nil {
		return fmt.Errorf("cannot read main and open PRs from GitHub, check the workflow permissions and API availability: %w", err)
	}
	return check(data, os.Getenv("GITHUB_REF_NAME"), strings.TrimSpace(string(head)), os.Getenv("RELEASE_EXCEPTION"))
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
