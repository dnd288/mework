package pipelines

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"mework/internal/agent"
	"mework/internal/config"
	"mework/internal/engine"
	"mework/internal/eventbus"
	"mework/internal/githubpr"
	"mework/internal/telemetry"
)

type PRReviewPipeline struct {
	cfg       *config.Config
	worktrees *engine.WorktreeManager
	telemetry *telemetry.Client
	prFetcher githubpr.Fetcher
}

func NewPRReviewPipeline(cfg *config.Config, worktrees *engine.WorktreeManager) *PRReviewPipeline {
	return &PRReviewPipeline{
		cfg:       cfg,
		worktrees: worktrees,
		telemetry: telemetry.NewClient(cfg.BlazoEndpoint, cfg.BlazoEnabled),
		prFetcher: githubpr.FetchPRMetadata,
	}
}

func (p *PRReviewPipeline) WithPRFetcher(fetcher githubpr.Fetcher) *PRReviewPipeline {
	p.prFetcher = fetcher
	return p
}

func (p *PRReviewPipeline) WithTelemetry(client *telemetry.Client) *PRReviewPipeline {
	if client != nil {
		p.telemetry = client
	}
	return p
}

func (p *PRReviewPipeline) Name() string {
	return "pr_review"
}

func (p *PRReviewPipeline) Execute(ctx context.Context, payload map[string]any) (result string, execErr error) {
	jobID, _ := payload["job_id"].(string)
	if jobID == "" {
		jobID = fmt.Sprintf("job-%d", time.Now().UnixNano())
	}

	project, _ := payload["project"].(string)
	if project == "" {
		project = "default"
	}

	repoPath, _ := payload["repo_path"].(string)
	if repoPath == "" {
		return "", fmt.Errorf("missing required 'repo_path'")
	}

	branch, _ := payload["branch"].(string)
	if branch == "" {
		branch = "HEAD"
	}

	prNumber := 0
	switch v := payload["pr_number"].(type) {
	case float64:
		prNumber = int(v)
	case int:
		prNumber = v
	}

	prURL, _ := payload["pr_url"].(string)
	triggerText, _ := payload["trigger_text"].(string)

	agentCfg := p.cfg.GetAgentSettings()
	blazoEndpoint, _ := p.cfg.GetBlazoSettings()

	agentName := fmt.Sprintf("pr_review:%s", project)
	runAttrs := map[string]any{
		"pipeline":  p.Name(),
		"project":   project,
		"repo_path": repoPath,
		"branch":    branch,
		"pr_number": prNumber,
		"agent_bin": agentCfg.Binary,
	}
	if prURL != "" {
		runAttrs["pr_url"] = prURL
	}

	tracker := p.telemetry.StartRun(ctx, jobID, agentName, runAttrs)
	defer func() {
		tracker.Finish(ctx, map[string]any{
			"output_length": len(result),
		}, execErr)
	}()

	corrID := eventbus.CorrelationIDForJob(p.Name(), payload)

	// 0. Pre-flight check: abort immediately if a GitHub PR is already MERGED or CLOSED.
	if prURL != "" && p.prFetcher != nil {
		preCtx, preCancel := context.WithTimeout(ctx, 10*time.Second)
		meta, metaErr := p.prFetcher(preCtx, prURL)
		preCancel()
		if metaErr == nil && meta != nil && !meta.IsOpen() {
			skipMsg := fmt.Sprintf("[%s] ⏹️ Bỏ qua review PR #%d vì trạng thái hiện tại là %s (không còn OPEN)",
				time.Now().Format("15:04:05"), prNumber, meta.State)
			tracker.Log(ctx, "info", skipMsg, "", map[string]any{"pr_state": meta.State})
			eventbus.Default().AppendCheckLog(corrID, skipMsg)
			return "", fmt.Errorf("%w: PR #%d is %s", githubpr.ErrPRNotOpen, prNumber, meta.State)
		}
	}

	// 1. Resolve Working Directory:
	// Run directly in repoPath by default so Coding Agent CLI has access to project skills (.agents/skills/) and .mcp.json.
	execDir := repoPath
	useWorktree, _ := payload["use_worktree"].(bool)
	if useWorktree {
		wtStart := time.Now()
		worktreePath, err := p.worktrees.Create(ctx, jobID, repoPath, branch)
		wtEnd := time.Now()
		if err != nil {
			wtErr := fmt.Errorf("failed to create worktree: %w", err)
			tracker.RecordSpan(ctx, "tool.git_worktree_add", telemetry.SpanTypeTool, wtStart, wtEnd, map[string]any{
				"tool.name": "git_worktree_add",
				"repo_path": repoPath,
				"branch":    branch,
			}, wtErr)
			return "", wtErr
		}
		execDir = worktreePath
		tracker.RecordSpan(ctx, "tool.git_worktree_add", telemetry.SpanTypeTool, wtStart, wtEnd, map[string]any{
			"tool.name":     "git_worktree_add",
			"repo_path":     repoPath,
			"branch":        branch,
			"worktree_path": worktreePath,
		}, nil)

		defer func() {
			rmStart := time.Now()
			rmErr := p.worktrees.Remove(jobID)
			tracker.RecordSpan(ctx, "tool.git_worktree_remove", telemetry.SpanTypeTool, rmStart, time.Now(), map[string]any{
				"tool.name":     "git_worktree_remove",
				"worktree_path": worktreePath,
			}, rmErr)
		}()
	}

	// 2. Spawn Coding Agent with periodic PR-state check loop
	agentTimeout := agentCfg.Timeout
	if agentTimeout <= 0 {
		agentTimeout = 10 * time.Minute
	}

	targetPRRef := prURL
	if targetPRRef == "" && prNumber > 0 {
		targetPRRef = fmt.Sprintf("#%d", prNumber)
	}

	promptTemplate := strings.TrimSpace(agentCfg.PRReviewPrompt)
	var prompt string
	if promptTemplate != "" {
		prompt = strings.ReplaceAll(promptTemplate, "{{pr_url}}", targetPRRef)
		prompt = strings.ReplaceAll(prompt, "{{pr_number}}", fmt.Sprintf("%d", prNumber))
		prompt = strings.ReplaceAll(prompt, "{{trigger_text}}", triggerText)
		if !strings.Contains(promptTemplate, "{{pr_url}}") && !strings.Contains(promptTemplate, "{{pr_number}}") && targetPRRef != "" {
			prompt = fmt.Sprintf("%s %s", prompt, targetPRRef)
		}
	} else {
		prompt = fmt.Sprintf("/pr-review %s", targetPRRef)
	}

	displayCmd := fmt.Sprintf(`%s -p %q`, agentCfg.Binary, prompt)
	payload["executed_command"] = displayCmd
	payload["working_dir"] = execDir

	fullPrompt := prompt + "\n\nLƯU Ý QUAN TRỌNG: Trước khi submit review lên GitHub/Azure DevOps, hãy kiểm tra lại trạng thái PR (ví dụ `gh pr view`). Nếu PR đã MERGED hoặc CLOSED thì KHÔNG submit review lên GitHub/Azure DevOps, chỉ ghi rõ PR đã được merge/đóng trong kết quả.\n\n" +
		"Sau khi hoàn tất review và submit lên GitHub/Azure DevOps, hãy kết thúc câu trả lời cuối cùng theo đúng 4 tag sau (KHÔNG chèn đường dẫn file:/// local):\n" +
		"===PR_SUMMARY===\n" +
		"(1-3 dòng tóm tắt ngắn gọn PR làm gì, thuộc issue/ticket nào nếu có, thay đổi chính ở đâu)\n" +
		"===VERDICT===\n" +
		"(Chỉ ghi 1 trong: APPROVED | APPROVED_WITH_SUGGESTIONS | REQUEST_CHANGES | COMMENT)\n" +
		"===COMMENTS_OVERVIEW===\n" +
		"(Tổng quan các nhận xét: số lượng Blocker / Major / Minor và các điểm đáng chú ý nhất, hoặc 'Không có issue cần sửa' nếu clean; kèm link review trên GitHub nếu có)\n" +
		"===MEZON_REPLY===\n" +
		"(1 đoạn ngắn gọn bằng Tiếng Việt để reply người request trên Mezon: nêu rõ Verdict Approved / Request Changes, tóm tắt nhanh điểm cần chú ý nếu có, kèm link PR/review)"

	checkInterval := agentCfg.PRCheckInterval
	if checkInterval <= 0 {
		checkInterval = 30 * time.Second
	}

	startEntry := fmt.Sprintf("[%s] ▶ Start process: %s (cwd: %s)", time.Now().Format("15:04:05"), displayCmd, execDir)
	var logsMu sync.Mutex
	checkLogs := []string{startEntry}
	payload["check_logs"] = append([]string(nil), checkLogs...)
	eventbus.Default().AppendCheckLog(corrID, startEntry)

	tracker.Log(ctx, "info", fmt.Sprintf("Spawning coding agent: %s (check interval=%s)", displayCmd, checkInterval), "", map[string]any{
		"working_dir":    execDir,
		"prompt":         prompt,
		"check_interval": checkInterval.String(),
	})

	res, runErr := agent.Run(ctx, agent.Request{
		Binary:        agentCfg.Binary,
		Prompt:        fullPrompt,
		WorkDir:       execDir,
		Timeout:       agentTimeout,
		StreamJSON:    agentCfg.StreamJSON,
		BlazoEndpoint: blazoEndpoint,
		CheckInterval: checkInterval,
		OnCheckTick: func(tickCtx context.Context, elapsed time.Duration, checkNum int) error {
			entry := fmt.Sprintf("[%s] ⏱️ Check #%d (%s): Tiến trình %s đang chạy, chờ hoàn tất...",
				time.Now().Format("15:04:05"), checkNum, elapsed.Round(time.Second), agentCfg.Binary)
			logsMu.Lock()
			checkLogs = append(checkLogs, entry)
			logsMu.Unlock()
			eventbus.Default().AppendCheckLog(corrID, entry)
			tracker.Log(tickCtx, "info", entry, "", map[string]any{
				"check_number": checkNum,
				"elapsed_sec":  elapsed.Round(time.Second).Seconds(),
			})

			if prURL != "" && p.prFetcher != nil {
				checkCtx, checkCancel := context.WithTimeout(tickCtx, 8*time.Second)
				meta, metaErr := p.prFetcher(checkCtx, prURL)
				checkCancel()
				if metaErr == nil && meta != nil && !meta.IsOpen() {
					abortEntry := fmt.Sprintf("[%s] ⏹️ PR #%d đã chuyển sang trạng thái %s trong lúc review — hủy tiến trình để tránh submit lên PR đã đóng.",
						time.Now().Format("15:04:05"), prNumber, meta.State)
					logsMu.Lock()
					checkLogs = append(checkLogs, abortEntry)
					logsMu.Unlock()
					eventbus.Default().AppendCheckLog(corrID, abortEntry)
					tracker.Log(tickCtx, "warn", abortEntry, "", map[string]any{"pr_state": meta.State})
					return fmt.Errorf("%w: PR #%d became %s during review", githubpr.ErrPRNotOpen, prNumber, meta.State)
				}
			}
			return nil
		},
	}, tracker)

	logsMu.Lock()
	finalLogs := append([]string(nil), checkLogs...)
	logsMu.Unlock()

	if runErr == nil {
		doneEntry := fmt.Sprintf("[%s] ✅ Check hoàn tất (%s): Đã xong review cho PR %s ➔ Bắn event agent_runner.onProcessCompleted",
			time.Now().Format("15:04:05"), res.Elapsed, targetPRRef)
		finalLogs = append(finalLogs, doneEntry)
		eventbus.Default().AppendCheckLog(corrID, doneEntry)
	} else {
		errEntry := fmt.Sprintf("[%s] ❌ Tiến trình kết thúc với lỗi sau %s", time.Now().Format("15:04:05"), res.Elapsed)
		finalLogs = append(finalLogs, errEntry)
		eventbus.Default().AppendCheckLog(corrID, errEntry)
	}
	payload["check_logs"] = finalLogs

	if runErr != nil {
		return res.Output, runErr
	}
	return res.Output, nil
}
