package email

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// ClassificationCache persists per-message classification results across syncs.
type ClassificationCache struct {
	mu      sync.RWMutex
	saveMu  sync.Mutex
	path    string
	entries map[string]ClassifiedEmail
}

// NewClassificationCache loads an existing JSON cache if present or creates an empty in-memory cache.
func NewClassificationCache(cachePath string) *ClassificationCache {
	c := &ClassificationCache{
		path:    strings.TrimSpace(cachePath),
		entries: make(map[string]ClassifiedEmail),
	}
	c.Load()
	return c
}

func cacheKey(msg EmailMessage) string {
	if strings.TrimSpace(msg.MessageID) != "" {
		return msg.MessageID
	}
	return fmt.Sprintf("%s:%d", msg.ID, msg.InternalDateMs)
}

func (c *ClassificationCache) Load() {
	if c.path == "" {
		return
	}
	raw, err := os.ReadFile(c.path)
	if err != nil {
		return
	}
	var parsed map[string]ClassifiedEmail
	if err := json.Unmarshal(raw, &parsed); err != nil {
		log.Printf("[EmailCache] warn: failed to load %s: %v", c.path, err)
		return
	}
	c.mu.Lock()
	for k, v := range parsed {
		c.entries[k] = v
	}
	c.mu.Unlock()
}

func (c *ClassificationCache) Count() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.entries)
}

func (c *ClassificationCache) TryGet(msg EmailMessage) (ClassifiedEmail, bool) {
	key := cacheKey(msg)
	c.mu.RLock()
	cached, ok := c.entries[key]
	if !ok {
		for _, v := range c.entries {
			if strings.EqualFold(v.ID, msg.ID) {
				cached = v
				ok = true
				break
			}
		}
	}
	c.mu.RUnlock()
	if !ok {
		return ClassifiedEmail{}, false
	}

	if strings.TrimSpace(cached.ImapLabel) == "" {
		if meta, found := CategoryByCode[strings.ToUpper(cached.Category)]; found {
			cached.ImapLabel = meta.ImapLabel
		}
	}
	cached.ID = msg.ID
	cached.MessageID = msg.MessageID
	cached.Source = "cache"
	cached.Subject = msg.Subject
	cached.FromDisplay = msg.FormatFromDisplay()
	cached.DateISO = msg.DateISO
	return cached, true
}

func (c *ClassificationCache) Put(msg EmailMessage, result ClassifiedEmail) {
	key := cacheKey(msg)
	c.mu.Lock()
	c.entries[key] = result
	c.mu.Unlock()
}

// UpdateCategoryByID updates any cached entries matching emailID, or inserts a user override entry.
func (c *ClassificationCache) UpdateCategoryByID(emailID, newCategory, reason string) bool {
	meta, ok := CategoryByCode[strings.ToUpper(strings.TrimSpace(newCategory))]
	if !ok {
		return false
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	matched := 0
	for k, prev := range c.entries {
		if strings.EqualFold(prev.ID, emailID) {
			prev.Category = meta.Code
			prev.Priority = meta.Priority
			prev.Confidence = 1.0
			prev.Action = meta.DefaultAction
			prev.TargetFolder = meta.TargetFolder
			prev.ImapLabel = meta.ImapLabel
			prev.NeedsReply = boolPtr(false)
			prev.Reason = reason
			prev.Source = "user"
			c.entries[k] = prev
			matched++
		}
	}

	if matched == 0 {
		c.entries[emailID] = ClassifiedEmail{
			ID:           emailID,
			MessageID:    emailID,
			Category:     meta.Code,
			Priority:     meta.Priority,
			Confidence:   1.0,
			Action:       meta.DefaultAction,
			TargetFolder: meta.TargetFolder,
			ImapLabel:    meta.ImapLabel,
			NeedsReply:   boolPtr(false),
			Reason:       reason,
			Source:       "user",
		}
	}
	return true
}

// Save atomically persists the classification cache to disk using a temporary file and rename.
func (c *ClassificationCache) Save() error {
	if c.path == "" {
		return nil
	}
	c.saveMu.Lock()
	defer c.saveMu.Unlock()

	c.mu.RLock()
	snapshot := make(map[string]ClassifiedEmail, len(c.entries))
	for k, v := range c.entries {
		snapshot[k] = v
	}
	c.mu.RUnlock()

	dir := filepath.Dir(c.path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(snapshot); err != nil {
		return err
	}

	tmpPath := fmt.Sprintf("%s.%d.tmp", c.path, os.Getpid())
	if err := os.WriteFile(tmpPath, buf.Bytes(), 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, c.path)
}
