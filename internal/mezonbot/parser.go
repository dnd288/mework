package mezonbot

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	mezon "github.com/quangledang23/mezon-sdk-go"

	"mework/internal/config"
)

// PRTrigger holds extracted PR review parameters from a chat message.
type PRTrigger struct {
	Project  string `json:"project"`
	RepoPath string `json:"repo_path"`
	PRNumber int    `json:"pr_number"`
	Branch   string `json:"branch"`
	PRURL    string `json:"pr_url,omitempty"`
	RawText  string `json:"raw_text"`
}

var (
	// GitHub: https://github.com/<owner>/<repo>/pull/<number>
	reGitHubPR = regexp.MustCompile(`https?://github\.com/([^/\s]+)/([^/\s#?]+)/pull/(\d+)`)

	// GitLab: https://<host>/<group...>/<repo>/-/merge_requests/<number>
	reGitLabMR = regexp.MustCompile(`https?://[^/\s]+/(?:[^/\s]+/)+([^/\s#?]+)/-/merge_requests/(\d+)`)

	// Azure DevOps: https://dev.azure.com/<org>/<project>/_git/<repo>/pullrequest/<number>
	// or https://<org>.visualstudio.com/<project>/_git/<repo>/pullrequest/<number>
	reAzurePR = regexp.MustCompile(`https?://[^/\s]+/(?:[^/\s]+/)*([^/\s]+)/_git/([^/\s#?]+)/pullrequest/(\d+)`)

	// Bitbucket: https://bitbucket.org/<owner>/<repo>/pull-requests/<number>
	reBitbucketPR = regexp.MustCompile(`https?://bitbucket\.org/([^/\s]+)/([^/\s#?]+)/pull-requests/(\d+)`)

	// Explicit branch hint inside message: branch: feat/foo or branch=feat/foo
	reBranchHint = regexp.MustCompile(`(?i)\bbranch\s*[:=]\s*([A-Za-z0-9._/\-]+)`)

	// Command syntax: *review, !review, /review
	// Matches:
	//   *review <project> <pr_num> [branch]
	//   *review #<pr_num> [branch]
	reReviewCmd = regexp.MustCompile(`(?i)(?:^|\s)[*!/]review\s+(?:#?(\d+)|([A-Za-z0-9._\-]+)\s+#?(\d+))(?:\s+([A-Za-z0-9._/\-]+))?`)
	reReviewIntent = regexp.MustCompile(`(?i)^[*!/]review(?:\s|$)`)
	reHelpCommand = regexp.MustCompile(`(?i)^[*!/]help\s*$`)
	reURL = regexp.MustCompile(`https?://\S+`)
)

// ExtractMessageText extracts plain text from a Mezon ChannelMessage content blob.
func ExtractMessageText(msg *mezon.ChannelMessage) string {
	if msg == nil || len(msg.Content) == 0 {
		return ""
	}
	if t := strings.TrimSpace(msg.ContentText()); t != "" {
		return t
	}
	var raw any
	if err := json.Unmarshal(msg.Content, &raw); err == nil {
		switch v := raw.(type) {
		case string:
			return strings.TrimSpace(v)
		case map[string]any:
			for _, k := range []string{"t", "text", "content"} {
				if s, ok := v[k].(string); ok && strings.TrimSpace(s) != "" {
					return strings.TrimSpace(s)
				}
			}
		}
	}
	return strings.TrimSpace(string(msg.Content))
}

// IsChannelAllowed checks whether channelID is permitted by the allowlist.
// An empty allowlist permits all channels.
func IsChannelAllowed(allowlist []string, channelID string) bool {
	if len(allowlist) == 0 {
		return true
	}
	if channelID == "" {
		return false
	}
	for _, allowed := range allowlist {
		if allowed == channelID {
			return true
		}
	}
	return false
}

// IsTargetMentioned checks if the message mentions any of targetUserIDs (e.g. human owner ID or bot IDs),
// or contains @ownerUsername/explicit owner name in text, or is a REPLY to a message sent by targetUserIDs/ownerUsername,
// or starts with an explicit review/help command (*review / !review / /review / *help).
func IsTargetMentioned(msg *mezon.ChannelMessage, text string, targetUserIDs []string, ownerUsername string) bool {
	matched, _ := MatchTargetReason(msg, text, targetUserIDs, ownerUsername)
	return matched
}

// HasOtherUserMentions reports whether msg explicitly @mentions a user other than
// targetUserIDs / ownerUsername (ignoring role and broadcast mentions like @here/@everyone/@all).
// If the target itself is mentioned in msg.Mentions, it returns false.
func HasOtherUserMentions(msg *mezon.ChannelMessage, targetUserIDs []string, ownerUsername string) bool {
	if msg == nil {
		return false
	}
	cleanOwner := strings.TrimPrefix(strings.TrimSpace(ownerUsername), "@")
	matched, _, hasOther := analyzeMentions(msg.Mentions, targetUserIDs, cleanOwner)
	if matched {
		return false
	}
	return hasOther
}

func analyzeMentions(mentions []mezon.Mention, targetUserIDs []string, cleanOwner string) (matched bool, reason string, hasOtherUserMentions bool) {
	for _, m := range mentions {
		for _, id := range targetUserIDs {
			if id != "" && m.UserID == id {
				return true, "mention:user_id", false
			}
		}
		if cleanOwner != "" && strings.EqualFold(strings.TrimPrefix(m.Username, "@"), cleanOwner) {
			return true, "mention:username", false
		}
		mentionUsername := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(m.Username), "@"))
		isBroadcast := mentionUsername == "here" || mentionUsername == "everyone" || mentionUsername == "all"
		isRoleMention := m.RoleID != "" && m.RoleID != "0"
		if (m.UserID != "" && m.UserID != "0") || (!isRoleMention && mentionUsername != "" && !isBroadcast) {
			hasOtherUserMentions = true
		}
	}
	return false, "", hasOtherUserMentions
}

// MatchTargetReason determines whether a message is addressed to the owner/bot and returns the reason string.
func MatchTargetReason(msg *mezon.ChannelMessage, text string, targetUserIDs []string, ownerUsername string) (bool, string) {
	trimmed := strings.TrimSpace(text)
	lower := strings.ToLower(trimmed)
	if reReviewIntent.MatchString(trimmed) {
		return true, "command:review"
	}
	if reHelpCommand.MatchString(trimmed) {
		return true, "command:help"
	}

	cleanOwner := strings.TrimPrefix(strings.TrimSpace(ownerUsername), "@")
	hasOtherUserMentions := false

	if msg != nil {
		// 1. Check @mentions array
		var mentionMatched bool
		var mentionReason string
		mentionMatched, mentionReason, hasOtherUserMentions = analyzeMentions(msg.Mentions, targetUserIDs, cleanOwner)
		if mentionMatched {
			return true, mentionReason
		}

		// 2. Check message reply references (replying to owner/bot's message)
		for _, ref := range msg.References {
			for _, id := range targetUserIDs {
				if id != "" && ref.MessageSenderID == id {
					return true, "reply:sender_id"
				}
			}
			if cleanOwner != "" {
				if strings.EqualFold(strings.TrimPrefix(ref.MessageSenderUsername, "@"), cleanOwner) ||
					strings.EqualFold(ref.MessageSenderClanNick, cleanOwner) ||
					strings.EqualFold(ref.MessageSenderDisplayName, cleanOwner) {
					return true, "reply:sender_name"
				}
			}
		}

		// 3. Check structured ReferencedMessage JSON sender fields only
		if refMap := decodeReferencedMessageMap(msg.ReferencedMessage); refMap != nil {
			for _, key := range []string{"sender_id", "message_sender_id"} {
				if sid := extractJSONStringVal(refMap[key]); sid != "" {
					for _, id := range targetUserIDs {
						if id != "" && sid == id {
							return true, "referenced_message:sender_id"
						}
					}
				}
			}
			if cleanOwner != "" {
				for _, key := range []string{
					"username", "message_sender_username",
					"clan_nick", "message_sender_clan_nick",
					"display_name", "message_sender_display_name",
				} {
					if name := strings.TrimPrefix(extractJSONStringVal(refMap[key]), "@"); name != "" && strings.EqualFold(name, cleanOwner) {
						return true, "referenced_message:sender_name"
					}
				}
			}
		}
	}

	if cleanOwner != "" {
		ownerLower := strings.ToLower(cleanOwner)
		lowerNoURLs := reURL.ReplaceAllString(lower, " ")
		if containsHandleToken(lowerNoURLs, "@"+ownerLower) {
			return true, "text:@owner_username"
		}
		if !hasOtherUserMentions && containsHandleToken(lowerNoURLs, ownerLower) {
			return true, "text:owner_username"
		}
		// Match first token of ownerLower (e.g. "alex.dev" -> "@alex" / "a alex" / "anh alex")
		// when no other user was explicitly @mentioned.
		if !hasOtherUserMentions {
			firstName := strings.TrimSpace(strings.Split(ownerLower, ".")[0])
			if len([]rune(firstName)) >= 3 {
				if containsHandleToken(lowerNoURLs, "@"+firstName) {
					return true, "text:short_mention:@" + firstName
				}
				for _, prefix := range []string{"a ", "anh "} {
					kw := prefix + firstName
					if containsWholePhrase(lowerNoURLs, kw) {
						return true, "text:vn_name:" + kw
					}
				}
			}
		}
	}

	return false, ""
}

func decodeReferencedMessageMap(raw json.RawMessage) map[string]any {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return nil
	}
	if s, ok := val.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		innerDec := json.NewDecoder(strings.NewReader(s))
		innerDec.UseNumber()
		var innerVal any
		if err := innerDec.Decode(&innerVal); err != nil {
			return nil
		}
		val = innerVal
	}
	m, _ := val.(map[string]any)
	return m
}

func extractJSONStringVal(v any) string {
	switch val := v.(type) {
	case string:
		return strings.TrimSpace(val)
	case json.Number:
		return val.String()
	default:
		return ""
	}
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isHandleRune(r rune) bool {
	return isWordRune(r) || r == '.' || r == '-' || r == '/' || r == '@'
}

func containsBounded(text, needle string, isBoundaryBlocking func(rune) bool) bool {
	if needle == "" || text == "" {
		return false
	}
	offset := 0
	for offset <= len(text) {
		idx := strings.Index(text[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)

		beforeBlocked := false
		if start > 0 {
			r, _ := utf8.DecodeLastRuneInString(text[:start])
			beforeBlocked = isBoundaryBlocking(r)
		}
		afterBlocked := false
		if end < len(text) {
			r, _ := utf8.DecodeRuneInString(text[end:])
			afterBlocked = isBoundaryBlocking(r)
		}
		if !beforeBlocked && !afterBlocked {
			return true
		}
		offset = start + 1
	}
	return false
}

func containsHandleToken(text, token string) bool {
	return containsBounded(text, token, isHandleRune)
}

func containsWholePhrase(text, phrase string) bool {
	return containsBounded(text, phrase, isWordRune)
}

// ExtractGitHubPRURLs returns all unique GitHub PR URLs in order of appearance.
func ExtractGitHubPRURLs(text string) []string {
	matches := reGitHubPR.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) != 4 {
			continue
		}
		key := strings.ToLower(m[1] + "/" + strings.TrimSuffix(m[2], ".git") + "#" + m[3])
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, m[0])
	}
	return out
}

// ParsePRTrigger extracts the first PR review details from a chat message text and resolves the local repo path.
func ParsePRTrigger(cfg *config.Config, channelID string, text string) (*PRTrigger, error) {
	triggers, err := ParsePRTriggers(cfg, channelID, text)
	if err != nil {
		return nil, err
	}
	if len(triggers) == 0 {
		return nil, nil
	}
	return triggers[0], nil
}

// ParsePRTriggers extracts all distinct PR review triggers from a chat message in order of appearance.
func ParsePRTriggers(cfg *config.Config, channelID string, text string) ([]*PRTrigger, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, nil
	}

	branch := ""
	// 1. Check explicit branch hint anywhere in text (e.g. "branch: feat/abc")
	if m := reBranchHint.FindStringSubmatch(trimmed); len(m) == 2 {
		branch = m[1]
	}

	type urlCandidate struct {
		startIdx int
		project  string
		prNumber int
		prURL    string
	}
	var candidates []urlCandidate
	appendRegexMatches := func(re *regexp.Regexp, projectGroup, numGroup int) {
		for _, loc := range re.FindAllStringSubmatchIndex(trimmed, -1) {
			if len(loc) <= projectGroup*2+1 || len(loc) <= numGroup*2+1 {
				continue
			}
			rawURL := trimmed[loc[0]:loc[1]]
			proj := strings.TrimSuffix(trimmed[loc[projectGroup*2]:loc[projectGroup*2+1]], ".git")
			num, _ := strconv.Atoi(trimmed[loc[numGroup*2]:loc[numGroup*2+1]])
			if num > 0 {
				candidates = append(candidates, urlCandidate{
					startIdx: loc[0],
					project:  proj,
					prNumber: num,
					prURL:    rawURL,
				})
			}
		}
	}

	// 2. Check all PR URLs (GitHub, GitLab, Azure DevOps, Bitbucket)
	appendRegexMatches(reGitHubPR, 2, 3)
	appendRegexMatches(reGitLabMR, 1, 2)
	appendRegexMatches(reAzurePR, 2, 3)
	appendRegexMatches(reBitbucketPR, 2, 3)

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].startIdx < candidates[j].startIdx
	})

	// Deduplicate candidates by (project, prNumber) while preserving order.
	deduped := make([]urlCandidate, 0, len(candidates))
	seenCand := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		key := fmt.Sprintf("%s#%d", strings.ToLower(c.project), c.prNumber)
		if seenCand[key] {
			continue
		}
		seenCand[key] = true
		deduped = append(deduped, c)
	}

	// 3. Fallback to explicit command (*review / !review / /review) if no URLs matched.
	if len(deduped) == 0 {
		if m := reReviewCmd.FindStringSubmatch(trimmed); len(m) == 5 {
			var project string
			var prNumber int
			if m[1] != "" {
				prNumber, _ = strconv.Atoi(m[1])
			} else {
				project = m[2]
				prNumber, _ = strconv.Atoi(m[3])
			}
			if branch == "" && m[4] != "" {
				branch = m[4]
			}
			if prNumber > 0 {
				deduped = append(deduped, urlCandidate{
					project:  project,
					prNumber: prNumber,
				})
			}
		}
	}

	if len(deduped) == 0 {
		if reReviewIntent.MatchString(trimmed) {
			return nil, fmt.Errorf("incomplete review command: use *review <project> <PR number> [branch], *review #<PR number> for a mapped channel, or send a PR URL")
		}
		return nil, nil
	}

	if branch == "" {
		branch = "HEAD"
	}

	var triggers []*PRTrigger
	seenResolved := make(map[string]bool, len(deduped))
	var firstErr error
	for _, c := range deduped {
		repoPath, resolvedProject, err := ResolveRepoPath(cfg, c.project, channelID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		resKey := fmt.Sprintf("%s#%d", repoPath, c.prNumber)
		if seenResolved[resKey] {
			continue
		}
		seenResolved[resKey] = true
		triggers = append(triggers, &PRTrigger{
			Project:  resolvedProject,
			RepoPath: repoPath,
			PRNumber: c.prNumber,
			Branch:   branch,
			PRURL:    c.prURL,
			RawText:  trimmed,
		})
	}

	if len(triggers) == 0 {
		return nil, firstErr
	}
	return triggers, nil
}

// ResolveRepoPath maps a project/repo name or channelID to a local Git repository directory.
func ResolveRepoPath(cfg *config.Config, project string, channelID string) (string, string, error) {
	project = strings.TrimSpace(project)

	if cfg != nil {
		// 1. Check explicit REPO_MAP by project name
		if project != "" && len(cfg.RepoMap) > 0 {
			if path, ok := cfg.RepoMap[project]; ok && dirExists(path) {
				return path, project, nil
			}
			for k, path := range cfg.RepoMap {
				if strings.EqualFold(k, project) && dirExists(path) {
					return path, k, nil
				}
			}
		}

		// 2. Check CHANNEL_REPO_MAP by channelID (if project is empty or matches)
		if channelID != "" && len(cfg.ChannelRepoMap) > 0 {
			if path, ok := cfg.ChannelRepoMap[channelID]; ok && dirExists(path) && (project == "" || strings.EqualFold(project, filepath.Base(path))) {
				if project == "" {
					project = filepath.Base(path)
				}
				return path, project, nil
			}
		}

		// 3. Auto-discover inside REPOS_BASE_DIR (e.g. ~/src/<project>)
		if project != "" && cfg.ReposBaseDir != "" {
			directCandidate := filepath.Join(cfg.ReposBaseDir, project)
			if isGitRepo(directCandidate) {
				return directCandidate, project, nil
			}
			// Case-insensitive or prefix directory lookup inside ReposBaseDir
			if entries, err := os.ReadDir(cfg.ReposBaseDir); err == nil {
				for _, entry := range entries {
					if entry.IsDir() && (strings.EqualFold(entry.Name(), project) || strings.Contains(strings.ToLower(project), strings.ToLower(entry.Name()))) {
						candidate := filepath.Join(cfg.ReposBaseDir, entry.Name())
						if isGitRepo(candidate) {
							return candidate, entry.Name(), nil
						}
					}
				}
			}
		}

		// 4. Fallback if REPO_MAP has a single configured entry
		if project == "" && len(cfg.RepoMap) == 1 {
			for name, path := range cfg.RepoMap {
				if dirExists(path) {
					return path, name, nil
				}
			}
		}
	}

	if project == "" {
		return "", "", fmt.Errorf("cannot determine project/repository for channel %q (specify project name or configure CHANNEL_REPO_MAP)", channelID)
	}
	return "", project, fmt.Errorf("local repository not found for project %q; configure REPO_MAP or place the repository in REPOS_BASE_DIR", project)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isGitRepo(path string) bool {
	if !dirExists(path) {
		return false
	}
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}
