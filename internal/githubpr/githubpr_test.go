package githubpr

import "testing"

func TestParseGitHubPRURL(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantOK    bool
		wantOwner string
		wantRepo  string
		wantNum   int
	}{
		{
			name:      "standard github PR URL",
			input:     "https://github.com/acme/demo-app/pull/101",
			wantOK:    true,
			wantOwner: "acme",
			wantRepo:  "demo-app",
			wantNum:   101,
		},
		{
			name:      "github PR URL with .git and query/fragment",
			input:     "see https://github.com/org/my-repo.git/pull/42?w=1#discussion_r123",
			wantOK:    true,
			wantOwner: "org",
			wantRepo:  "my-repo",
			wantNum:   42,
		},
		{
			name:   "azure devops PR URL",
			input:  "https://dev.azure.com/acme/DemoProject/_git/demo-e2e/pullrequest/201?_a=overview",
			wantOK: false,
		},
		{
			name:   "gitlab MR URL",
			input:  "https://gitlab.com/org/team/repo/-/merge_requests/19",
			wantOK: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			owner, repo, num, ok := ParseGitHubPRURL(tc.input)
			if ok != tc.wantOK {
				t.Fatalf("got ok=%v, want %v", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			if owner != tc.wantOwner || repo != tc.wantRepo || num != tc.wantNum {
				t.Fatalf("got (%q, %q, %d), want (%q, %q, %d)", owner, repo, num, tc.wantOwner, tc.wantRepo, tc.wantNum)
			}
		})
	}
}

func TestParsePRMetadataJSONAndHelpers(t *testing.T) {
	raw := []byte(`{
		"author": {"login": "alice-dev"},
		"isDraft": false,
		"reviewRequests": [
			{"login": "bob-reviewer"},
			{"slug": "core-reviewers", "name": "Core Reviewers"}
		],
		"state": "OPEN",
		"url": "https://github.com/acme/demo-app/pull/102"
	}`)

	meta, err := ParsePRMetadataJSON("acme", "demo-app", 102, raw)
	if err != nil {
		t.Fatalf("ParsePRMetadataJSON failed: %v", err)
	}
	if !meta.IsOpen() {
		t.Fatalf("expected IsOpen()=true, state=%q", meta.State)
	}
	if !meta.HasRequestedReviewer("@Bob-Reviewer") {
		t.Fatalf("expected HasRequestedReviewer to match case-insensitively")
	}
	if meta.HasRequestedReviewer("carol-dev") {
		t.Fatalf("unexpected match for non-requested reviewer")
	}
	if !meta.IsAuthoredBy("alice-dev") || meta.IsAuthoredBy("bob-reviewer") {
		t.Fatalf("unexpected IsAuthoredBy result for author=%q", meta.AuthorLogin)
	}
	if len(meta.RequestedTeams) != 1 || meta.RequestedTeams[0] != "core-reviewers" {
		t.Fatalf("unexpected RequestedTeams: %+v", meta.RequestedTeams)
	}

	meta.State = "MERGED"
	if meta.IsOpen() {
		t.Fatalf("expected IsOpen()=false when state=MERGED")
	}
}
