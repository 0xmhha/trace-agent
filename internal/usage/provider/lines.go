package provider

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/0xmhha/trace-agent/internal/usage"
)

const (
	providerCursorVersion = 1
	maxOpenCalls          = 256
	maxIDLen              = 128
	maxCursorLen          = 1 << 20
	maxTailLines          = 10_000
	readChunkSize         = 32 << 10
	titleMaskFactor       = 4
	offsetIDPrefix        = "@"
)

type rawLine struct {
	data       []byte
	start      int64
	size       int64
	terminated bool
	oversized  bool
}

type streamReader struct {
	r       *bufio.Reader
	off     int64
	maxLine int
}

func newStreamReader(r io.Reader, base int64, maxLine int) *streamReader {
	return &streamReader{
		r:       bufio.NewReaderSize(r, readChunkSize),
		off:     base,
		maxLine: maxLine,
	}
}

// nextScan reads only complete newline-terminated lines (for background Scan:
// an incomplete trailing line stays unread for the next scan pass).
func (sr *streamReader) nextScan() (ln rawLine, ok bool, err error) {
	start := sr.off
	var buf []byte
	oversized := false
	for {
		frag, isPrefix, readErr := sr.r.ReadLine()
		if len(frag) > 0 {
			sr.off += int64(len(frag))
			if !oversized {
				if len(buf)+len(frag) > sr.maxLine {
					oversized = true
					buf = nil
				} else {
					buf = append(buf, frag...)
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				// Leave an unterminated trailing line for a later pass.
				sr.off = start
				return rawLine{}, false, nil
			}
			return rawLine{}, false, readErr
		}
		if !isPrefix {
			// ReadLine consumed \n (or \r\n); determine exact bytes consumed
			//Wait: bufio.ReadLine strips either "\n" or "\r\n"! Because byte
			// offsets must be exact, readSlice('\n') is exact!
			break
		}
	}
	return rawLine{}, false, nil
}

// readExactLine reads until '\n' or EOF preserving exact byte counts.
func readExactLine(br *bufio.Reader, maxLine int) (data []byte, size int64, terminated, oversized bool, err error) {
	for {
		slice, readErr := br.ReadSlice('\n')
		if len(slice) > 0 {
			size += int64(len(slice))
			if slice[len(slice)-1] == '\n' {
				terminated = true
			}
			body := slice
			if terminated {
				body = bytes.TrimSuffix(body, []byte{'\n'})
				body = bytes.TrimSuffix(body, []byte{'\r'})
			}
			if !oversized {
				if len(data)+len(body) > maxLine {
					oversized = true
					data = nil
				} else {
					data = append(data, body...)
				}
			}
		}
		if terminated {
			return data, size, true, oversized, nil
		}
		if errors.Is(readErr, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(readErr, io.EOF) {
			return data, size, false, oversized, nil
		}
		if readErr != nil {
			return nil, size, false, oversized, readErr
		}
	}
}

func (sr *streamReader) nextForScan() (ln rawLine, ok bool, err error) {
	start := sr.off
	data, size, terminated, oversized, err := readExactLine(sr.r, sr.maxLine)
	if err != nil {
		return rawLine{}, false, err
	}
	if size == 0 || !terminated {
		return rawLine{}, false, nil
	}
	sr.off += size
	return rawLine{data: data, start: start, size: size, terminated: true, oversized: oversized}, true, nil
}

func (sr *streamReader) nextForTimeline() (ln rawLine, err error) {
	start := sr.off
	data, size, terminated, oversized, err := readExactLine(sr.r, sr.maxLine)
	if err != nil {
		return rawLine{}, err
	}
	if size == 0 {
		return rawLine{}, io.EOF
	}
	sr.off += size
	return rawLine{data: data, start: start, size: size, terminated: terminated, oversized: oversized}, nil
}

type openToolCall struct {
	ID       string             `json:"i"`
	Name     string             `json:"n"`
	Category usage.ToolCategory `json:"k"`
	Command  string             `json:"d,omitempty"`
	AtMs     int64              `json:"t"`
}

type pageState struct {
	Open  []openToolCall `json:"c,omitempty"`
	Model string         `json:"m,omitempty"`
}

func (s pageState) clone() pageState {
	return pageState{Open: slices.Clone(s.Open), Model: s.Model}
}

func (s *pageState) pushCall(c openToolCall) {
	if c.ID == "" || len(c.ID) > maxIDLen {
		return
	}
	s.Open = slices.DeleteFunc(s.Open, func(x openToolCall) bool { return x.ID == c.ID })
	if len(s.Open) >= maxOpenCalls {
		s.Open = slices.Delete(s.Open, 0, len(s.Open)-maxOpenCalls+1)
	}
	s.Open = append(s.Open, c)
}

func (s *pageState) popCall(id string) (openToolCall, bool) {
	i := slices.IndexFunc(s.Open, func(x openToolCall) bool { return x.ID == id })
	if i < 0 {
		return openToolCall{}, false
	}
	c := s.Open[i]
	s.Open = slices.Delete(s.Open, i, i+1)
	return c, true
}

type providerCursorWire struct {
	Version int            `json:"v"`
	Offset  int64          `json:"o"`
	Open    []openToolCall `json:"c,omitempty"`
	Model   string         `json:"m,omitempty"`
}

func encodePageCursor(offset int64, st pageState) (string, error) {
	raw, err := json.Marshal(providerCursorWire{
		Version: providerCursorVersion,
		Offset:  offset,
		Open:    st.Open,
		Model:   st.Model,
	})
	if err != nil {
		return "", fmt.Errorf("encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func decodePageCursor(cursor string) (int64, pageState, error) {
	if cursor == "" {
		return 0, pageState{}, nil
	}
	if len(cursor) > maxCursorLen {
		return 0, pageState{}, fmt.Errorf("%w: cursor too long", usage.ErrBadRequest)
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, pageState{}, fmt.Errorf("%w: cursor encoding", usage.ErrBadRequest)
	}
	var wire providerCursorWire
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&wire); err != nil {
		return 0, pageState{}, fmt.Errorf("%w: cursor content", usage.ErrBadRequest)
	}
	if wire.Version != providerCursorVersion || wire.Offset < 0 || len(wire.Open) > maxOpenCalls {
		return 0, pageState{}, fmt.Errorf("%w: invalid cursor", usage.ErrBadRequest)
	}
	return wire.Offset, pageState{Open: wire.Open, Model: usage.CutLabel(wire.Model)}, nil
}

func seekToLineStart(r io.ReadSeeker, offset int64) error {
	if offset == 0 {
		if _, err := r.Seek(0, io.SeekStart); err != nil {
			return fmt.Errorf("seek transcript: %w", err)
		}
		return nil
	}
	if _, err := r.Seek(offset-1, io.SeekStart); err != nil {
		return fmt.Errorf("seek transcript: %w", err)
	}
	var prev [1]byte
	if _, err := io.ReadFull(r, prev[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return fmt.Errorf("%w: cursor beyond end of transcript", usage.ErrBadRequest)
		}
		return fmt.Errorf("read transcript: %w", err)
	}
	if prev[0] != '\n' {
		return fmt.Errorf("%w: cursor not at line start", usage.ErrBadRequest)
	}
	return nil
}

func resolvePageLimit(requested int) (int, error) {
	switch {
	case requested < 0:
		return 0, fmt.Errorf("%w: negative limit", usage.ErrBadRequest)
	case requested == 0:
		return usage.DefaultPageSize, nil
	case requested > usage.MaxPageSize:
		return usage.MaxPageSize, nil
	default:
		return requested, nil
	}
}

type lineItemFunc func(data []byte, start int64, st *pageState) (items []usage.TimelineItem, ok bool)

func readPagedTimeline(r io.ReadSeeker, req usage.TimelineRequest, convert lineItemFunc) (usage.TimelinePage, error) {
	limit, err := resolvePageLimit(req.Limit)
	if err != nil {
		return usage.TimelinePage{}, err
	}
	offset, st, err := decodePageCursor(req.Cursor)
	if err != nil {
		return usage.TimelinePage{}, err
	}
	if err := seekToLineStart(r, offset); err != nil {
		return usage.TimelinePage{}, err
	}
	page := usage.TimelinePage{Source: usage.SourceAvailable, Items: []usage.TimelineItem{}}
	sr := newStreamReader(r, offset, usage.MaxLineBytes)
	tail := 0
	for {
		ln, err := sr.nextForTimeline()
		if errors.Is(err, io.EOF) {
			return page, nil
		}
		if err != nil {
			return usage.TimelinePage{}, fmt.Errorf("read transcript: %w", err)
		}
		full := len(page.Items) >= limit
		var (
			items  []usage.TimelineItem
			ok     bool
			before pageState
		)
		if ln.oversized {
			page.Skipped++
		} else {
			if full {
				before = st.clone()
			}
			items, ok = convert(ln.data, ln.start, &st)
			if !ok && ln.terminated {
				page.Skipped++
			}
		}
		if full && len(items) > 0 {
			page.NextCursor, err = encodePageCursor(ln.start, before)
			if err != nil {
				return usage.TimelinePage{}, err
			}
			return page, nil
		}
		if !full {
			if ok {
				page.Items = append(page.Items, items...)
			}
			continue
		}
		tail++
		if tail >= maxTailLines && ln.terminated {
			page.NextCursor, err = encodePageCursor(sr.off, st)
			if err != nil {
				return usage.TimelinePage{}, err
			}
			return page, nil
		}
	}
}

// displayText clips to MaxMaskInput, masks secrets and clips to MaxTimelineText.
func displayText(s string) (masked string, truncated bool, count int) {
	if s == "" {
		return "", false, 0
	}
	pre, cut1 := clipBytes(s, usage.MaxMaskInput)
	out, n := usage.Mask(pre)
	final, cut2 := clipBytes(out, usage.MaxTimelineText)
	return final, cut1 || cut2, n
}

func clipBytes(s string, maxBytes int) (string, bool) {
	if len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// maskJSONValue pretty-prints and masks secrets inside a JSON object/array/string.
func maskJSONValue(raw json.RawMessage) (text string, truncated bool, masked int) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return "", false, 0
	}
	var decoded any
	if err := json.Unmarshal(trimmed, &decoded); err != nil {
		return displayText(string(trimmed))
	}
	cleaned, trunc, count := scrubValue("", decoded)
	pretty, err := json.MarshalIndent(cleaned, "", "  ")
	if err != nil {
		return displayText(string(trimmed))
	}
	final, cut := clipBytes(string(pretty), usage.MaxTimelineText)
	return final, trunc || cut, count
}

func scrubValue(key string, v any) (any, bool, int) {
	if key != "" && usage.SecretKey(key) {
		switch x := v.(type) {
		case string:
			if x == "" {
				return "", false, 0
			}
			return usage.MaskToken, false, 1
		case map[string]any, []any:
			return usage.MaskToken, false, 1
		default:
			return v, false, 0
		}
	}
	switch x := v.(type) {
	case string:
		pre, cut := clipBytes(x, usage.MaxMaskInput)
		out, n := usage.Mask(pre)
		return out, cut, n
	case map[string]any:
		res := make(map[string]any, len(x))
		trunc := false
		total := 0
		for k, val := range x {
			c, tr, n := scrubValue(k, val)
			res[k] = c
			trunc = trunc || tr
			total += n
		}
		return res, trunc, total
	case []any:
		res := make([]any, len(x))
		trunc := false
		total := 0
		for i, val := range x {
			c, tr, n := scrubValue("", val)
			res[i] = c
			trunc = trunc || tr
			total += n
		}
		return res, trunc, total
	default:
		return v, false, 0
	}
}

func parseTimestamp(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.000Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

func cleanPromptTitle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// If wrapped in <USER_REQUEST> ... <task> ... </task>, prefer <task> body!
	if idx := strings.Index(s, "<task>"); idx >= 0 {
		rest := s[idx+len("<task>"):]
		if end := strings.Index(rest, "</task>"); end >= 0 {
			rest = rest[:end]
		}
		if trimmed := strings.TrimSpace(rest); trimmed != "" {
			s = trimmed
		}
	}
	// Strip remaining XML-style structural tags on their own lines.
	var lines []string
	for _, ln := range strings.Split(s, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "<") && strings.HasSuffix(t, ">") && !strings.Contains(t[1:len(t)-1], " ") {
			continue
		}
		lines = append(lines, t)
		if len(lines) >= 2 {
			break
		}
	}
	joined := strings.Join(lines, " ")
	if joined == "" {
		joined = s
	}
	masked, _ := usage.Mask(usage.CutRunes(joined, titleMaskFactor*usage.MaxLabelLen))
	return usage.CutLabel(masked)
}

func itemID(base string, start int64, idx int) string {
	id := base
	if id == "" || len(id) > maxIDLen || strings.HasPrefix(id, offsetIDPrefix) {
		id = offsetIDPrefix + strconv.FormatInt(start, 10)
	}
	return id + ":" + strconv.Itoa(idx)
}
