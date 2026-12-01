package provider

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/0xmhha/trace-agent/internal/usage"
)

const (
	transcriptExt   = ".jsonl"
	subagentsDir    = "subagents"
	agentFilePrefix = "agent-"
	agySystemDir    = ".system_generated"
	agyLogsDir      = "logs"
	agyFullLog      = "transcript_full.jsonl"
	agyCompactLog   = "transcript.jsonl"
	maxWalkDepth    = 6
)

func discoverRoot(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID string, excluded map[string]struct{}) ([]Candidate, error) {
	switch src.Client {
	case usage.ClientAntigravity:
		return discoverAntigravity(ctx, root, src, primaryRootID, excluded)
	case usage.ClientCodex:
		return discoverCodex(ctx, root, src, primaryRootID, excluded)
	case usage.ClientAuto:
		return discoverAuto(ctx, root, src, primaryRootID, excluded)
	default:
		return discoverClaude(ctx, root, src, primaryRootID, excluded)
	}
}

// discoverClaude handles both the standard ~/.claude/projects layout
// (<project>/<session>.jsonl + <project>/<session>/subagents/agent-<id>.jsonl)
// and a single Claude project folder (<session>.jsonl + <session>/subagents/*.jsonl).
func discoverClaude(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID string, excluded map[string]struct{}) ([]Candidate, error) {
	entries, err := readSortedDir(root, ".")
	if err != nil {
		return nil, err
	}
	var (
		files      []Candidate
		directRoot []fs.DirEntry
		errs       []error
	)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), transcriptExt) {
			directRoot = append(directRoot, entry)
			continue
		}
		if !entry.IsDir() {
			continue
		}
		key := entry.Name()
		if _, skip := excluded[key]; skip {
			continue
		}
		found, listErr := claudeProjectFiles(root, src, primaryRootID, key)
		files = append(files, found...)
		if listErr != nil {
			errs = append(errs, listErr)
		}
	}
	// Support selecting a single Claude project directory directly as a custom folder.
	if len(directRoot) > 0 {
		projKey := defaultProjectKey(src, "claude-project")
		if _, skip := excluded[projKey]; !skip {
			found, listErr := claudeDirectFiles(root, src, primaryRootID, projKey, entries)
			files = append(files, found...)
			if listErr != nil {
				errs = append(errs, listErr)
			}
		}
	}
	return files, errors.Join(errs...)
}

func claudeProjectFiles(root *os.Root, src usage.SourceRoot, primaryRootID, project string) ([]Candidate, error) {
	entries, err := readSortedDir(root, project)
	if err != nil {
		return nil, ignoreNotExist(err)
	}
	var (
		files, nested []Candidate
		errs          []error
	)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			found, listErr := claudeSubagentFiles(root, src, primaryRootID, project, path.Join(project, name), name)
			nested = append(nested, found...)
			errs = append(errs, listErr)
			continue
		}
		sessionID, ok := strings.CutSuffix(name, transcriptExt)
		if !ok || sessionID == "" {
			continue
		}
		cand, ok, statErr := makeCandidate(entry, src, primaryRootID, project, path.Join(project, name), usage.ClientClaude)
		errs = append(errs, statErr)
		if ok {
			cand.SessionID = sessionID
			files = append(files, cand)
		}
	}
	return append(files, nested...), errors.Join(errs...)
}

func claudeDirectFiles(root *os.Root, src usage.SourceRoot, primaryRootID, project string, entries []fs.DirEntry) ([]Candidate, error) {
	var (
		files, nested []Candidate
		errs          []error
	)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() {
			found, listErr := claudeSubagentFiles(root, src, primaryRootID, project, name, name)
			nested = append(nested, found...)
			errs = append(errs, listErr)
			continue
		}
		sessionID, ok := strings.CutSuffix(name, transcriptExt)
		if !ok || sessionID == "" {
			continue
		}
		cand, ok, statErr := makeCandidate(entry, src, primaryRootID, project, name, usage.ClientClaude)
		errs = append(errs, statErr)
		if ok {
			cand.SessionID = sessionID
			files = append(files, cand)
		}
	}
	return append(files, nested...), errors.Join(errs...)
}

func claudeSubagentFiles(root *os.Root, src usage.SourceRoot, primaryRootID, project, sessionDir, sessionID string) ([]Candidate, error) {
	dir := path.Join(sessionDir, subagentsDir)
	info, err := root.Lstat(filepath.FromSlash(dir))
	if err != nil {
		return nil, ignoreNotExist(err)
	}
	if !info.IsDir() {
		return nil, nil
	}
	entries, err := readSortedDir(root, dir)
	if err != nil {
		return nil, ignoreNotExist(err)
	}
	var (
		files []Candidate
		errs  []error
	)
	for _, entry := range entries {
		name := entry.Name()
		stem, ok := strings.CutSuffix(name, transcriptExt)
		if !ok {
			continue
		}
		agentID := strings.TrimPrefix(stem, agentFilePrefix)
		if agentID == "" {
			continue
		}
		cand, ok, statErr := makeCandidate(entry, src, primaryRootID, project, path.Join(dir, name), usage.ClientClaude)
		errs = append(errs, statErr)
		if ok {
			cand.SessionID, cand.AgentID = sessionID, agentID
			files = append(files, cand)
		}
	}
	return files, errors.Join(errs...)
}

// discoverAntigravity finds <conv-id>/.system_generated/logs/transcript_full.jsonl
// (falling back to transcript.jsonl when full is absent), as well as a single
// conversation folder or standalone .jsonl transcripts.
func discoverAntigravity(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID string, excluded map[string]struct{}) ([]Candidate, error) {
	projKey := defaultProjectKey(src, "antigravity-cli")
	if _, skip := excluded[projKey]; skip {
		return nil, nil
	}
	entries, err := readSortedDir(root, ".")
	if err != nil {
		return nil, err
	}
	var (
		files []Candidate
		errs  []error
	)
	// Check if root itself is a single Antigravity conversation folder (<conv>/.system_generated/logs/...).
	if single, ok, singleErr := antigravityConvLog(root, src, primaryRootID, projKey, ".", filepath.Base(src.Path)); singleErr != nil {
		errs = append(errs, singleErr)
	} else if ok {
		files = append(files, single)
		return files, errors.Join(errs...)
	}

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if entry.IsDir() {
			if strings.HasPrefix(name, ".") {
				continue
			}
			cand, ok, convErr := antigravityConvLog(root, src, primaryRootID, projKey, name, name)
			errs = append(errs, convErr)
			if ok {
				files = append(files, cand)
			}
			continue
		}
		if stem, ok := strings.CutSuffix(name, transcriptExt); ok && stem != "" {
			cand, ok, statErr := makeCandidate(entry, src, primaryRootID, projKey, name, usage.ClientAntigravity)
			errs = append(errs, statErr)
			if ok {
				cand.SessionID = stem
				files = append(files, cand)
			}
		}
	}
	return files, errors.Join(errs...)
}

func antigravityConvLog(root *os.Root, src usage.SourceRoot, primaryRootID, projKey, convRel, convID string) (Candidate, bool, error) {
	logsRel := path.Join(convRel, agySystemDir, agyLogsDir)
	if convRel == "." {
		logsRel = path.Join(agySystemDir, agyLogsDir)
	}
	info, err := root.Lstat(filepath.FromSlash(logsRel))
	if err != nil || !info.IsDir() {
		return Candidate{}, false, ignoreNotExist(err)
	}
	entries, err := readSortedDir(root, logsRel)
	if err != nil {
		return Candidate{}, false, ignoreNotExist(err)
	}
	var chosen fs.DirEntry
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if e.Name() == agyFullLog {
			chosen = e
			break
		}
		if e.Name() == agyCompactLog && chosen == nil {
			chosen = e
		}
	}
	if chosen == nil {
		return Candidate{}, false, nil
	}
	rel := path.Join(logsRel, chosen.Name())
	cand, ok, err := makeCandidate(chosen, src, primaryRootID, projKey, rel, usage.ClientAntigravity)
	if !ok || err != nil {
		return Candidate{}, false, err
	}
	cand.SessionID = convID
	return cand, true, nil
}

// discoverCodex walks ~/.codex/sessions (e.g. YYYY/MM/DD/rollout-*.jsonl) up to
// maxWalkDepth without following symbolic links.
func discoverCodex(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID string, excluded map[string]struct{}) ([]Candidate, error) {
	projKey := defaultProjectKey(src, "codex-sessions")
	if _, skip := excluded[projKey]; skip {
		return nil, nil
	}
	return walkJSONL(ctx, root, src, primaryRootID, projKey, usage.ClientCodex, ".", 0)
}

// discoverAuto inspects an arbitrary user-selected directory: it recognizes
// Antigravity conversation directories, Claude subagent directories and any
// regular .jsonl files, marking ClientAuto so Scan/Timeline detect each file.
func discoverAuto(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID string, excluded map[string]struct{}) ([]Candidate, error) {
	projKey := defaultProjectKey(src, filepath.Base(src.Path))
	if _, skip := excluded[projKey]; skip {
		return nil, nil
	}
	// If root itself is an Antigravity conversation directory, pick its log.
	if cand, ok, _ := antigravityConvLog(root, src, primaryRootID, projKey, ".", filepath.Base(src.Path)); ok {
		return []Candidate{cand}, nil
	}
	return walkAuto(ctx, root, src, primaryRootID, projKey, ".", 0)
}

func walkAuto(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID, projKey, relDir string, depth int) ([]Candidate, error) {
	if depth > maxWalkDepth {
		return nil, nil
	}
	entries, err := readSortedDir(root, relDir)
	if err != nil {
		return nil, ignoreNotExist(err)
	}
	// If this directory holds both transcript_full.jsonl and transcript.jsonl,
	// prefer transcript_full.jsonl so the same Antigravity session is not read twice.
	hasFull := false
	for _, e := range entries {
		if e.Type().IsRegular() && e.Name() == agyFullLog {
			hasFull = true
			break
		}
	}
	var (
		files []Candidate
		errs  []error
	)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if shouldSkipDir(name) {
			continue
		}
		childRel := name
		if relDir != "." {
			childRel = path.Join(relDir, name)
		}
		if entry.IsDir() {
			// Check if child directory is an Antigravity conversation directory.
			if cand, ok, convErr := antigravityConvLog(root, src, primaryRootID, projKey, childRel, name); convErr != nil {
				errs = append(errs, convErr)
			} else if ok {
				files = append(files, cand)
				continue
			}
			// Check if child directory is a Claude subagents directory.
			if name == subagentsDir && relDir != "." {
				parentSession := path.Base(relDir)
				found, subErr := claudeSubagentFiles(root, src, primaryRootID, projKey, relDir, parentSession)
				files = append(files, found...)
				errs = append(errs, subErr)
				continue
			}
			nested, walkErr := walkAuto(ctx, root, src, primaryRootID, projKey, childRel, depth+1)
			files = append(files, nested...)
			errs = append(errs, walkErr)
			continue
		}
		if hasFull && name == agyCompactLog {
			continue
		}
		stem, ok := strings.CutSuffix(name, transcriptExt)
		if !ok || stem == "" {
			continue
		}
		cand, ok, statErr := makeCandidate(entry, src, primaryRootID, projKey, childRel, usage.ClientAuto)
		errs = append(errs, statErr)
		if ok {
			// Leave SessionID empty on auto/codex files when embedded metadata
			// carries the canonical session ID, or derive a fallback inside Scan.
			files = append(files, cand)
		}
	}
	return files, errors.Join(errs...)
}

func walkJSONL(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID, projKey string, client usage.AgentClient, relDir string, depth int) ([]Candidate, error) {
	if depth > maxWalkDepth {
		return nil, nil
	}
	entries, err := readSortedDir(root, relDir)
	if err != nil {
		return nil, ignoreNotExist(err)
	}
	var (
		files []Candidate
		errs  []error
	)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		name := entry.Name()
		if shouldSkipDir(name) {
			continue
		}
		childRel := name
		if relDir != "." {
			childRel = path.Join(relDir, name)
		}
		if entry.IsDir() {
			nested, walkErr := walkJSONL(ctx, root, src, primaryRootID, projKey, client, childRel, depth+1)
			files = append(files, nested...)
			errs = append(errs, walkErr)
			continue
		}
		stem, ok := strings.CutSuffix(name, transcriptExt)
		if !ok || stem == "" {
			continue
		}
		cand, ok, statErr := makeCandidate(entry, src, primaryRootID, projKey, childRel, client)
		errs = append(errs, statErr)
		if ok {
			files = append(files, cand)
		}
	}
	return files, errors.Join(errs...)
}

func shouldSkipDir(name string) bool {
	switch name {
	case ".git", "node_modules", "chunks", "scratch", ".user_uploaded", "steps":
		return true
	}
	return false
}

func defaultProjectKey(src usage.SourceRoot, fallback string) string {
	if src.Kind == usage.RootCustom {
		base := filepath.Base(src.Path)
		if base != "" && base != "." && base != string(filepath.Separator) {
			return "custom:" + usage.CutLabel(base)
		}
	}
	return fallback
}

func makeCandidate(entry fs.DirEntry, src usage.SourceRoot, primaryRootID, project, relSlash string, client usage.AgentClient) (Candidate, bool, error) {
	if !entry.Type().IsRegular() {
		return Candidate{}, false, nil
	}
	info, err := entry.Info()
	if err != nil {
		return Candidate{}, false, ignoreNotExist(err)
	}
	if !info.Mode().IsRegular() {
		return Candidate{}, false, nil
	}
	return Candidate{
		Ref: usage.FileRef{
			RootID:     src.ID,
			Client:     client,
			Path:       usage.FormatStoredPath(src.ID, primaryRootID, relSlash),
			ProjectKey: project,
			Size:       info.Size(),
			ModTime:    info.ModTime(),
		},
	}, true, nil
}

func readSortedDir(root *os.Root, relSlash string) ([]fs.DirEntry, error) {
	d, err := root.Open(filepath.FromSlash(relSlash))
	if err != nil {
		return nil, err
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return nil, err
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, nil
}

func ignoreNotExist(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
