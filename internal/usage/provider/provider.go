// Package provider implements multi-client session discovery, transcript
// scanning and timeline reading across Claude Code, Antigravity CLI, Codex and
// user-selected custom directories.
package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/0xmhha/trace-agent/internal/usage"
	"github.com/0xmhha/trace-agent/internal/usage/timeline"
	"github.com/0xmhha/trace-agent/internal/usage/transcript"
)

// Candidate describes one discovered transcript file ready to be scanned.
type Candidate struct {
	Ref       usage.FileRef
	SessionID string
	AgentID   string
}

// Adapter defines the strategy contract for one AI agent client's transcripts.
type Adapter interface {
	Client() usage.AgentClient
	Scan(r io.Reader, in usage.ScanInput) (usage.Batch, error)
	Timeline(r io.ReadSeeker, req usage.TimelineRequest) (usage.TimelinePage, error)
}

type claudeAdapter struct{}

func (claudeAdapter) Client() usage.AgentClient { return usage.ClientClaude }

func (claudeAdapter) Scan(r io.Reader, in usage.ScanInput) (usage.Batch, error) {
	in.Client = usage.ClientClaude
	batch, err := transcript.Scan(r, in)
	batch.Session.Client = usage.ClientClaude
	batch.Session.RootID = in.RootID
	return batch, err
}

func (claudeAdapter) Timeline(r io.ReadSeeker, req usage.TimelineRequest) (usage.TimelinePage, error) {
	return timeline.Read(r, req)
}

var registry = map[usage.AgentClient]Adapter{
	usage.ClientClaude:      claudeAdapter{},
	usage.ClientAntigravity: antigravityAdapter{},
	usage.ClientCodex:       codexAdapter{},
}

// Lookup returns the adapter for client, defaulting unknown or empty values to
// Claude Code.
func Lookup(client usage.AgentClient) Adapter {
	if a, ok := registry[client]; ok {
		return a
	}
	return registry[usage.ClientClaude]
}

// Scan parses a transcript chunk using the client adapter selected by in.Client
// (or auto-detecting the format when in.Client is ClientAuto). It satisfies
// service.ScanFunc.
func Scan(r io.Reader, in usage.ScanInput) (usage.Batch, error) {
	client := in.Client
	if client == usage.ClientAuto {
		br := bufio.NewReaderSize(r, 64<<10)
		peeked, _ := peekFirstJSONLine(br)
		client = DetectClient(peeked)
		r = br
	}
	in.Client = usage.EffectiveClient(client)
	return Lookup(in.Client).Scan(r, in)
}

// Timeline reads one display page of a transcript using req.Client (or
// auto-detecting the format from the start of r when req.Client is empty or
// ClientAuto). It satisfies service.TimelineFunc.
func Timeline(r io.ReadSeeker, req usage.TimelineRequest) (usage.TimelinePage, error) {
	if r == nil {
		return usage.TimelinePage{}, fmt.Errorf("%w: no transcript reader", usage.ErrBadRequest)
	}
	client := req.Client
	if client == "" || client == usage.ClientAuto {
		detected, err := detectSeeker(r)
		if err != nil {
			return usage.TimelinePage{}, err
		}
		client = detected
	}
	req.Client = usage.EffectiveClient(client)
	return Lookup(req.Client).Timeline(r, req)
}

// DetectClient inspects one JSONL line and identifies whether it belongs to
// Antigravity CLI, Codex or Claude Code.
func DetectClient(line []byte) usage.AgentClient {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return usage.ClientClaude
	}
	var probe struct {
		StepIndex *int            `json:"step_index"`
		Source    string          `json:"source"`
		CreatedAt string          `json:"created_at"`
		Type      string          `json:"type"`
		Payload   json.RawMessage `json:"payload"`
		Record    *struct {
			Type string `json:"type"`
		} `json:"record"`
	}
	if json.Unmarshal(trimmed, &probe) != nil {
		return usage.ClientClaude
	}
	if probe.StepIndex != nil || (probe.CreatedAt != "" && (probe.Source == "USER_EXPLICIT" || probe.Source == "MODEL" || probe.Source == "SYSTEM")) {
		return usage.ClientAntigravity
	}
	kind := probe.Type
	if probe.Record != nil && probe.Record.Type != "" {
		kind = probe.Record.Type
	}
	switch kind {
	case "session_meta", "event_msg", "turn_context", "response_item":
		return usage.ClientCodex
	}
	if strings.HasPrefix(kind, "USER_INPUT") || kind == "PLANNER_RESPONSE" || kind == "FINAL_RESPONSE" {
		return usage.ClientAntigravity
	}
	return usage.ClientClaude
}

func detectSeeker(r io.ReadSeeker) (usage.AgentClient, error) {
	cur, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return usage.ClientClaude, fmt.Errorf("seek transcript: %w", err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return usage.ClientClaude, fmt.Errorf("seek transcript: %w", err)
	}
	br := bufio.NewReaderSize(r, 16<<10)
	line, _ := peekFirstJSONLine(br)
	client := DetectClient(line)
	if _, err := r.Seek(cur, io.SeekStart); err != nil {
		return usage.ClientClaude, fmt.Errorf("restore transcript offset: %w", err)
	}
	return client, nil
}

// peekFirstJSONLine reads without advancing br when the first non-empty line
// fits in the buffer; when used with Scan on a fresh bufio.Reader, Peek leaves
// all bytes unread for the downstream line scanner!
func peekFirstJSONLine(br *bufio.Reader) ([]byte, error) {
	data, err := br.Peek(min(br.Size(), 16<<10))
	if len(data) == 0 {
		return nil, err
	}
	for len(data) > 0 {
		nl := bytes.IndexByte(data, '\n')
		var line []byte
		if nl >= 0 {
			line = bytes.TrimSpace(data[:nl])
			data = data[nl+1:]
		} else {
			line = bytes.TrimSpace(data)
			data = nil
		}
		if len(line) > 0 {
			return line, nil
		}
	}
	return nil, nil
}

// Discover lists all regular transcript files inside root according to src.
func Discover(ctx context.Context, root *os.Root, src usage.SourceRoot, primaryRootID string, excluded map[string]struct{}) ([]Candidate, error) {
	return discoverRoot(ctx, root, src, primaryRootID, excluded)
}
