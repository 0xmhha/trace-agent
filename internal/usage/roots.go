package usage

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Environment variables that relocate each client's default session directory.
const (
	EnvClaudeConfigDir     = "CLAUDE_CONFIG_DIR"
	EnvAntigravityBrainDir = "ANTIGRAVITY_BRAIN_DIR"
	EnvAntigravityHome     = "ANTIGRAVITY_CLI_HOME"
	EnvCodexHome           = "CODEX_HOME"

	homePrefix = "~"
	// rootPathSep separates a non-primary RootID from a root-relative path in
	// the file cursor and stream tables. A relative path never starts with a
	// colon-slash pair after filepath.IsLocal validation.
	rootPathSep = ":/"
)

// DefaultClientRoots resolves the default session roots of Claude Code,
// Antigravity CLI and Codex for the current user environment.
func DefaultClientRoots(getenv func(string) string, homeDir func() (string, error)) ([]SourceRoot, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}
	home, homeErr := homeDir()
	if homeErr == nil && home != "" && !filepath.IsAbs(home) {
		homeErr = errors.New("home directory is not absolute")
	}
	cleanHome := ""
	if homeErr == nil && home != "" {
		cleanHome = filepath.Clean(home)
	}

	resolve := func(client AgentClient, rawPath string) (SourceRoot, bool, error) {
		if rawPath == "" {
			return SourceRoot{}, false, nil
		}
		abs, err := filepath.Abs(rawPath)
		if err != nil {
			return SourceRoot{}, false, fmt.Errorf("resolve %s root: %w", client, err)
		}
		info, statErr := os.Stat(abs)
		exists := statErr == nil && info.IsDir()
		return SourceRoot{
			ID:      DefaultRootID(client),
			Client:  client,
			Kind:    RootDefault,
			Path:    abs,
			Label:   HomeRelative(abs, cleanHome),
			Enabled: true,
			Exists:  exists,
		}, true, nil
	}

	var roots []SourceRoot

	// 1. Claude Code: $CLAUDE_CONFIG_DIR/projects or ~/.claude/projects
	claudePath := ""
	if dir := getenv(EnvClaudeConfigDir); dir != "" {
		claudePath = filepath.Join(dir, "projects")
	} else if cleanHome != "" {
		claudePath = filepath.Join(cleanHome, ".claude", "projects")
	}
	if r, ok, err := resolve(ClientClaude, claudePath); err != nil {
		return nil, err
	} else if ok {
		roots = append(roots, r)
	}

	// 2. Antigravity CLI: $ANTIGRAVITY_BRAIN_DIR, $ANTIGRAVITY_CLI_HOME/brain,
	// or ~/.gemini/antigravity-cli/brain (falling back to ~/.gemini/antigravity/brain if present).
	agyPath := ""
	switch {
	case getenv(EnvAntigravityBrainDir) != "":
		agyPath = getenv(EnvAntigravityBrainDir)
	case getenv(EnvAntigravityHome) != "":
		agyPath = filepath.Join(getenv(EnvAntigravityHome), "brain")
	case cleanHome != "":
		cliBrain := filepath.Join(cleanHome, ".gemini", "antigravity-cli", "brain")
		altBrain := filepath.Join(cleanHome, ".gemini", "antigravity", "brain")
		agyPath = cliBrain
		if _, err := os.Stat(cliBrain); err != nil {
			if info, altErr := os.Stat(altBrain); altErr == nil && info.IsDir() {
				agyPath = altBrain
			}
		}
	}
	if r, ok, err := resolve(ClientAntigravity, agyPath); err != nil {
		return nil, err
	} else if ok {
		roots = append(roots, r)
	}

	// 3. Codex CLI: $CODEX_HOME/sessions or ~/.codex/sessions
	codexPath := ""
	if dir := getenv(EnvCodexHome); dir != "" {
		codexPath = filepath.Join(dir, "sessions")
	} else if cleanHome != "" {
		codexPath = filepath.Join(cleanHome, ".codex", "sessions")
	}
	if r, ok, err := resolve(ClientCodex, codexPath); err != nil {
		return nil, err
	} else if ok {
		roots = append(roots, r)
	}

	if len(roots) == 0 && homeErr != nil {
		return nil, fmt.Errorf("resolve default transcript roots: %w", homeErr)
	}
	return roots, nil
}

// HomeRelative replaces a leading home directory with "~" so account names are
// not exposed in labels.
func HomeRelative(path, home string) string {
	if home == "" {
		return path
	}
	home = filepath.Clean(home)
	if path == home {
		return homePrefix
	}
	prefix := strings.TrimSuffix(home, string(filepath.Separator)) + string(filepath.Separator)
	if rest, ok := strings.CutPrefix(path, prefix); ok {
		return homePrefix + string(filepath.Separator) + rest
	}
	return path
}

// CustomRootID derives a deterministic, URL-safe identifier for a custom
// directory path.
func CustomRootID(absPath string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(absPath)))
	return "custom:" + hex.EncodeToString(sum[:8])
}

// FormatStoredPath builds the cursor/stream path stored in SQLite. Paths under
// the primary root keep their bare relative form for backward compatibility;
// paths under secondary or custom roots carry a "<rootID>:/" prefix.
func FormatStoredPath(rootID, primaryRootID, relSlash string) string {
	if rootID == "" || rootID == primaryRootID {
		return relSlash
	}
	return rootID + rootPathSep + relSlash
}

// SplitStoredPath extracts the root ID and root-relative slash path from a
// stored file path. Bare paths belong to primaryRootID.
func SplitStoredPath(stored, primaryRootID string) (rootID, relSlash string) {
	if prefix, rest, ok := strings.Cut(stored, rootPathSep); ok && prefix != "" && rest != "" {
		return prefix, rest
	}
	return primaryRootID, stored
}
