package email

import (
	"context"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
)

// ResolveProvider selects between Jev System One ("jev") and OpenAI-compatible ("openai") classifiers.
func ResolveProvider(requestedProvider, jevAPIKey string, fallbackToOpenAI bool) (string, error) {
	req := strings.ToLower(strings.TrimSpace(requestedProvider))
	hasJevKey := strings.TrimSpace(jevAPIKey) != ""

	switch req {
	case "jev", "systemone":
		if hasJevKey {
			return "jev", nil
		}
		if fallbackToOpenAI {
			return "openai", nil
		}
		return "", fmt.Errorf("EMAIL_CLASSIFIER_PROVIDER=jev but TYPESAFE_API_KEY is missing")
	case "openai", "llm":
		return "openai", nil
	default:
		if hasJevKey {
			return "jev", nil
		}
		return "openai", nil
	}
}

// ClassifyMailbox runs Cache -> Deterministic Prefilter -> Jev / OpenAI classification over messages.
func ClassifyMailbox(
	ctx context.Context,
	messages []EmailMessage,
	opts ClassifierOptions,
	cache *ClassificationCache,
	useCache bool,
) ([]ClassifiedEmail, ClassificationStats, string, error) {
	if cache == nil {
		cache = NewClassificationCache("")
	}
	rules := LoadRules(opts.RulesFile)

	var (
		mu          sync.Mutex
		resultsByID = make(map[string]ClassifiedEmail, len(messages))
		toClassify  []EmailMessage
		stats       = ClassificationStats{Total: len(messages)}
	)

	for _, msg := range messages {
		if useCache {
			if cached, ok := cache.TryGet(msg); ok {
				resultsByID[msg.ID] = cached
				stats.FromCache++
				continue
			}
		}
		if ruleRes := ClassifyDeterministic(msg, rules); ruleRes != nil {
			resultsByID[msg.ID] = *ruleRes
			cache.Put(msg, *ruleRes)
			stats.FromRules++
			continue
		}
		toClassify = append(toClassify, msg)
	}

	if stats.FromRules > 0 {
		_ = cache.Save()
	}

	activeProvider, err := ResolveProvider(opts.Provider, opts.Jev.APIKey, opts.FallbackToOpenAI)
	if err != nil {
		return nil, stats, "", err
	}

	if len(toClassify) > 0 {
		if activeProvider == "jev" {
			jevCount, jevErr := classifyWithJev(ctx, toClassify, opts, cache, &mu, resultsByID)
			stats.FromJev = jevCount
			if jevErr != nil {
				if !opts.FallbackToOpenAI {
					_ = cache.Save()
					return nil, stats, activeProvider, jevErr
				}
				log.Printf("[EmailClassifier] warn: Jev System One error (%v) — falling back to OpenAI-compatible", jevErr)
				mu.Lock()
				var remaining []EmailMessage
				for _, m := range toClassify {
					if _, ok := resultsByID[m.ID]; !ok {
						remaining = append(remaining, m)
					}
				}
				mu.Unlock()
				if len(remaining) > 0 {
					activeProvider = "openai (fallback)"
					llmCount, batches, llmErr := classifyWithOpenAI(ctx, remaining, opts, cache, &mu, resultsByID)
					stats.FromLLM = llmCount
					stats.LLMBatches = batches
					if llmErr != nil {
						_ = cache.Save()
						return nil, stats, activeProvider, llmErr
					}
				}
			}
		} else {
			llmCount, batches, llmErr := classifyWithOpenAI(ctx, toClassify, opts, cache, &mu, resultsByID)
			stats.FromLLM = llmCount
			stats.LLMBatches = batches
			if llmErr != nil {
				_ = cache.Save()
				return nil, stats, activeProvider, llmErr
			}
		}
		_ = cache.Save()
	}

	ordered := make([]ClassifiedEmail, 0, len(resultsByID))
	mu.Lock()
	for _, msg := range messages {
		if res, ok := resultsByID[msg.ID]; ok {
			ordered = append(ordered, res)
		}
	}
	mu.Unlock()

	return ordered, stats, activeProvider, nil
}

func classifyWithJev(
	ctx context.Context,
	items []EmailMessage,
	opts ClassifierOptions,
	cache *ClassificationCache,
	mu *sync.Mutex,
	resultsByID map[string]ClassifiedEmail,
) (int, error) {
	client := NewJevClient(opts.Jev, opts.InstructionsFile)
	conc := opts.Jev.MaxConcurrency
	if conc <= 0 {
		conc = 5
	}
	sem := make(chan struct{}, conc)

	var (
		wg       sync.WaitGroup
		done     atomic.Int32
		errMu    sync.Mutex
		firstErr error
	)

	for _, msg := range items {
		wg.Add(1)
		go func(m EmailMessage) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errMu.Lock()
				if firstErr == nil {
					firstErr = ctx.Err()
				}
				errMu.Unlock()
				return
			}

			res, err := client.ClassifyOne(ctx, m)
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}

			mu.Lock()
			resultsByID[m.ID] = res
			mu.Unlock()
			cache.Put(m, res)
			if n := done.Add(1); n%10 == 0 {
				_ = cache.Save()
			}
		}(msg)
	}

	wg.Wait()
	return int(done.Load()), firstErr
}

func classifyWithOpenAI(
	ctx context.Context,
	items []EmailMessage,
	opts ClassifierOptions,
	cache *ClassificationCache,
	mu *sync.Mutex,
	resultsByID map[string]ClassifiedEmail,
) (int, int, error) {
	batchSize := opts.OpenAI.BatchSize
	if batchSize <= 0 {
		batchSize = 20
	}
	conc := opts.OpenAI.MaxConcurrency
	if conc <= 0 {
		conc = 3
	}

	var batches [][]EmailMessage
	for i := 0; i < len(items); i += batchSize {
		end := i + batchSize
		if end > len(items) {
			end = len(items)
		}
		batches = append(batches, items[i:end])
	}

	client := NewOpenAIClient(opts.OpenAI, opts.InstructionsFile)
	sem := make(chan struct{}, conc)

	var (
		wg        sync.WaitGroup
		doneCount atomic.Int32
		errMu     sync.Mutex
		firstErr  error
	)

	for _, batch := range batches {
		wg.Add(1)
		go func(b []EmailMessage) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				errMu.Lock()
				if firstErr == nil {
					firstErr = ctx.Err()
				}
				errMu.Unlock()
				return
			}

			batchResults, err := client.ClassifyBatch(ctx, b)
			if err != nil {
				errMu.Lock()
				if firstErr == nil {
					firstErr = err
				}
				errMu.Unlock()
				return
			}

			msgByID := make(map[string]EmailMessage, len(b))
			for _, m := range b {
				msgByID[strings.ToLower(m.ID)] = m
			}

			mu.Lock()
			for _, res := range batchResults {
				resultsByID[res.ID] = res
				if m, ok := msgByID[strings.ToLower(res.ID)]; ok {
					cache.Put(m, res)
				}
				doneCount.Add(1)
			}
			mu.Unlock()
			_ = cache.Save()
		}(batch)
	}

	wg.Wait()
	return int(doneCount.Load()), len(batches), firstErr
}

// ExecuteActions applies IMAP labels, stars important messages, and moves junk/archive emails.
// Labels are always applied before moving messages so keyword flags persist in destination folders.
func ExecuteActions(
	ctx context.Context,
	client MailboxClient,
	results []ClassifiedEmail,
	minConfidence float64,
	applyLabels bool,
) (ExecutionSummary, error) {
	if minConfidence <= 0 {
		minConfidence = 0.85
	}
	createdFolders, err := client.EnsureStandardFolders(ctx)
	if err != nil {
		return ExecutionSummary{}, err
	}

	var starIDs []string
	moveGroups := map[string][]string{
		"Archive": nil,
		"Spam":    nil,
		"Trash":   nil,
	}
	idToLabel := make(map[string]string)
	skippedLowConf := 0

	for _, r := range results {
		if r.Confidence < minConfidence {
			skippedLowConf++
			continue
		}

		if applyLabels {
			label := strings.TrimSpace(r.ImapLabel)
			if label == "" {
				if meta, ok := CategoryByCode[strings.ToUpper(r.Category)]; ok {
					label = meta.ImapLabel
				}
			}
			if label != "" {
				idToLabel[r.ID] = label
			}
		}

		if strings.EqualFold(r.Action, "star_keep") {
			starIDs = append(starIDs, r.ID)
		} else if !ProtectedCategories[strings.ToUpper(r.Category)] {
			switch strings.ToLower(r.Action) {
			case "archive":
				moveGroups["Archive"] = append(moveGroups["Archive"], r.ID)
			case "move_spam":
				moveGroups["Spam"] = append(moveGroups["Spam"], r.ID)
			case "move_trash":
				moveGroups["Trash"] = append(moveGroups["Trash"], r.ID)
			}
		}
	}

	labeledSummary := map[string]int{}
	if applyLabels && len(idToLabel) > 0 {
		labeledSummary, err = client.ApplyLabels(ctx, idToLabel)
		if err != nil {
			return ExecutionSummary{}, err
		}
	}

	if len(starIDs) > 0 {
		if err := client.ModifyMessages(ctx, starIDs, []string{"STARRED"}, nil); err != nil {
			return ExecutionSummary{}, err
		}
	}

	movedSummary := map[string]int{
		"Archive": 0,
		"Spam":    0,
		"Trash":   0,
	}
	for _, folder := range []string{"Archive", "Spam", "Trash"} {
		ids := moveGroups[folder]
		if len(ids) == 0 {
			continue
		}
		if err := client.ModifyMessages(ctx, ids, []string{folder}, []string{"INBOX"}); err != nil {
			return ExecutionSummary{}, err
		}
		movedSummary[folder] = len(ids)
	}

	return ExecutionSummary{
		CreatedFolders:       createdFolders,
		Labeled:              labeledSummary,
		Starred:              len(starIDs),
		Moved:                movedSummary,
		SkippedLowConfidence: skippedLowConf,
	}, nil
}
