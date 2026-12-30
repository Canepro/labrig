package main

import (
	"strings"
	"testing"
)

const head = "0123456789abcdef0123456789abcdef01234567"
const older = "1111111111111111111111111111111111111111"

const ready = `{
 "number":7,"headRefOid":"` + head + `","isDraft":false,"reviewDecision":null,
 "labels":{"nodes":[],"pageInfo":{"hasNextPage":false}},
 "latestOpinionatedReviews":{"nodes":[{"authorCanPushToRepository":true,"state":"APPROVED","commit":{"oid":"` + head + `"}}],"pageInfo":{"hasNextPage":false}},
 "commits":{"nodes":[{"commit":{"oid":"` + head + `","statusCheckRollup":{"state":"SUCCESS"}}}]}
}`

func snapshot(pulls string) string {
	return `{"data":{"repository":{"ref":{"target":{"oid":"` + head + `"}},"pullRequests":{"pageInfo":{"hasNextPage":false},"nodes":[` + pulls + `]}}}}`
}

func TestBatch(t *testing.T) {
	draft := strings.Replace(ready, `"isDraft":false`, `"isDraft":true`, 1)
	unreviewed := strings.Replace(ready, "APPROVED", "DISMISSED", 1)
	marked := strings.Replace(unreviewed, `"nodes":[]`, `"nodes":[{"name":"release-ready"}]`, 1)
	outside := func(p string) string {
		return strings.Replace(p, `"authorCanPushToRepository":true`, `"authorCanPushToRepository":false`, 1)
	}
	for _, tc := range []struct {
		name, response, commit, exception, want string
	}{
		{"current", snapshot(""), head, "", ""},
		{"public approval ignored", snapshot(outside(ready)), head, "", ""},
		{"public objection cannot unmark", snapshot(outside(strings.Replace(marked, "DISMISSED", "CHANGES_REQUESTED", 1))), head, "", "#7"},
		{"unknown reviewer authority", snapshot(strings.Replace(ready, "authorCanPushToRepository", "missing", 1)), head, "", "incomplete"},
		{"historical commit gone", snapshot(strings.Replace(ready, `"commit":{"oid":"`+head+`"}`, `"commit":null`, 1)), head, "", ""},
		{"missing review commit", snapshot(strings.Replace(ready, `"commit":`, `"missing":`, 1)), head, "", "incomplete"},
		{"all holds", snapshot(ready + "," + strings.Replace(ready, `"number":7`, `"number":8`, 1)), older, "", "main commit\ninclude ready pull request #7 before tagging the release\ninclude ready pull request #8"},
		{"newer main", snapshot(""), older, "", "main"},
		{"ready after draft", snapshot(draft + "," + ready), head, "", "#7"},
		{"approval on old head", snapshot(strings.Replace(ready, `"oid":"`+head, `"oid":"`+older, 1)), head, "", ""},
		{"not reviewed", snapshot(unreviewed), head, "", ""},
		{"explicitly marked", snapshot(marked), head, "", "#7"},
		{"marked without checks", snapshot(strings.Replace(marked, `{"state":"SUCCESS"}`, "null", 1)), head, "", "#7"},
		{"unmarked without checks", snapshot(strings.Replace(ready, `{"state":"SUCCESS"}`, "null", 1)), head, "", ""},
		{"review still required", snapshot(strings.Replace(marked, `"reviewDecision":null`, `"reviewDecision":"REVIEW_REQUIRED"`, 1)), head, "", ""},
		{"marked draft", snapshot(strings.Replace(marked, `"isDraft":false`, `"isDraft":true`, 1)), head, "", ""},
		{"failed checks", snapshot(strings.Replace(ready, "SUCCESS", "FAILURE", 1)), head, "", ""},
		{"checks still running", snapshot(strings.Replace(marked, "SUCCESS", "PENDING", 1)), head, "", ""},
		{"changes requested", snapshot(strings.Replace(marked, "DISMISSED", "CHANGES_REQUESTED", 1)), head, "", ""},
		{"urgent fix", snapshot(ready), older, "v1 " + older + " live-fault #31", ""},
		{"security fix", snapshot(ready), head, "v1 " + head + " urgent-security #9", ""},
		{"different tag", snapshot(ready), head, "v2 " + head + " live-fault #31", "#7"},
		{"different commit", snapshot(ready), head, "v1 " + older + " live-fault #31", "#7"},
		{"missing issue", snapshot(ready), head, "v1 " + head + " live-fault", "#7"},
		{"unknown reason", snapshot(ready), head, "v1 " + head + " hurry #31", "#7"},
		{"unreadable", "{}", head, "", "incomplete"},
		{"partial response", strings.Replace(snapshot(""), "{", `{"errors":[{}],`, 1), head, "", "incomplete"},
		{"extra page", strings.Replace(snapshot(""), "false", "true", 1), head, "", "incomplete"},
		{"incomplete labels", snapshot(strings.Replace(ready, `"hasNextPage":false`, `"hasNextPage":true`, 1)), head, "", "incomplete"},
		{"incomplete reviews", snapshot(strings.Replace(ready, `"latestOpinionatedReviews"`, `"missing"`, 1)), head, "v1 " + head + " live-fault #31", "incomplete"},
		{"wrong head", snapshot(strings.Replace(ready, `"headRefOid":"`+head, `"headRefOid":"`+older, 1)), head, "", "incomplete"},
		{"missing checks field", snapshot(strings.Replace(ready, "statusCheckRollup", "missing", 1)), head, "", "incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := check([]byte(tc.response), "v1", tc.commit, tc.exception)
			if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, wanted %q", err, tc.want)
			}
		})
	}
}
