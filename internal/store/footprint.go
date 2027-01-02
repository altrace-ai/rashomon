package store

// This file accounts for what the five declared stores hold, walks one session
// through preview, enable, inspect, detach and delete, and finds and redacts
// synthetic secret and restricted markers. Every read, write and removal goes
// through an os.Root opened on a declared store, so a link cannot take it
// outside.

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// StoreCategory names one of the declared stores.
type StoreCategory string

// The stores.
const (
	CategoryGraph      StoreCategory = "graph"
	CategoryMetadata   StoreCategory = "metadata"
	CategoryTranscript StoreCategory = "transcript"
	CategoryExport     StoreCategory = "export"
	CategoryCache      StoreCategory = "cache"
)

// FootprintRoots is where each store lives. An empty root is not configured.
type FootprintRoots struct {
	Graph      string
	Metadata   string
	Transcript string
	Export     string
	Cache      string
}

type fpStore struct {
	category StoreCategory
	root     string
}

// stores lists the roots in category-name order.
func (r FootprintRoots) stores() []fpStore {
	return []fpStore{
		{CategoryCache, r.Cache},
		{CategoryExport, r.Export},
		{CategoryGraph, r.Graph},
		{CategoryMetadata, r.Metadata},
		{CategoryTranscript, r.Transcript},
	}
}

type fpError string

func (e fpError) Error() string { return string(e) }

// The errors of the footprint and first-run operations. No error text holds a
// marker.
const (
	ErrInvalidTransition fpError = "store: invalid lifecycle transition"
	ErrInvalidRoots      fpError = "store: invalid store roots"
	ErrRootNotEmpty      fpError = "store: store root holds data this lifecycle does not own"
	ErrScanIncomplete    fpError = "store: marker scan incomplete"
	ErrInvalidMarker     fpError = "store: invalid custom marker"
	ErrInvalidSession    fpError = "store: invalid session id"
	ErrPurgeIncomplete   fpError = "store: purge incomplete"
)

const (
	fpMaxEntries   = 100000
	fpMaxReadBytes = 8 << 20
	fpOwnerMarker  = ".rashomon-footprint"
)

// CategoryFootprint is what one store holds.
type CategoryFootprint struct {
	Category        StoreCategory
	Root            string
	Exists          bool
	Files           int
	Bytes           int64
	SkippedSymlinks int
	Unreadable      int
	Gaps            []string
}

// FootprintReport is what every store holds, sorted by category.
type FootprintReport struct {
	Categories           []CategoryFootprint
	TotalFiles           int
	TotalBytes           int64
	TotalSkippedSymlinks int
	TotalUnreadable      int
}

func MeasureFootprint(roots FootprintRoots) (FootprintReport, error) {
	var rep FootprintReport
	for _, s := range roots.stores() {
		if s.root != "" && !filepath.IsAbs(s.root) {
			return FootprintReport{}, fmt.Errorf("%w: %s root is not absolute", ErrInvalidRoots, s.category)
		}
		l := fpList(s.root)
		c := CategoryFootprint{
			Category: s.category, Root: s.root, Exists: l.exists, Files: len(l.files),
			SkippedSymlinks: l.symlinks, Unreadable: l.unreadable, Gaps: l.gaps,
		}
		for _, f := range l.files {
			c.Bytes += f.size
		}
		rep.Categories = append(rep.Categories, c)
		rep.TotalFiles += c.Files
		rep.TotalBytes += c.Bytes
		rep.TotalSkippedSymlinks += c.SkippedSymlinks
		rep.TotalUnreadable += c.Unreadable
	}
	return rep, nil
}

// MarkerHit locates one marker. It holds the kind and place, never the value.
type MarkerHit struct {
	Category StoreCategory
	Path     string
	Kind     string
	Offset   int
	Length   int
}

type fpSpan struct {
	from, to int
	kind     string
}

type fpPattern struct {
	prefix, kind string
	min          int // token bytes required after the prefix
}

func fpPatterns() [5]fpPattern {
	return [5]fpPattern{
		{"sk-synth-", "synthetic_api_key", 0},
		{"AKIA", "aws_access_key_id", 4},
		{"SYNTH_SECRET_", "synthetic_secret", 0},
		{"RESTRICTED_MARKER_", "restricted_marker", 0},
		{"PRIVATE_TOKEN_", "private_token", 0},
	}
}

func fpReplacement(kind string) string { return "[REDACTED:" + kind + "]" }

// fpCheckMarkers refuses custom markers that a redaction could leave standing.
func fpCheckMarkers(custom []string) error {
	kinds := []string{"custom"}
	for _, p := range fpPatterns() {
		kinds = append(kinds, p.kind)
	}
	for i, m := range custom {
		bad := len(m) < 4 || strings.ContainsAny(m, "[]")
		for _, k := range kinds {
			bad = bad || strings.Contains(fpReplacement(k), m)
		}
		if bad {
			return fmt.Errorf("%w: marker %d is short, bracketed or part of a replacement", ErrInvalidMarker, i)
		}
	}
	return nil
}

func fpTokenByte(c byte) bool {
	return c == '_' || c == '-' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// fpFind returns the marked spans of b in order, overlapping ones joined.
func fpFind(b []byte, custom []string) []fpSpan {
	var spans []fpSpan
	each := func(lit string, found func(at int)) {
		for from := 0; ; {
			i := bytes.Index(b[from:], []byte(lit))
			if i < 0 {
				return
			}
			found(from + i)
			from += i + 1
		}
	}
	for _, p := range fpPatterns() {
		each(p.prefix, func(at int) {
			end := at + len(p.prefix)
			for end < len(b) && fpTokenByte(b[end]) {
				end++
			}
			if end-at-len(p.prefix) >= p.min {
				spans = append(spans, fpSpan{at, end, p.kind})
			}
		})
	}
	for _, m := range custom {
		each(m, func(at int) { spans = append(spans, fpSpan{at, at + len(m), "custom"}) })
	}
	slices.SortFunc(spans, func(x, y fpSpan) int {
		return cmp.Or(cmp.Compare(x.from, y.from), cmp.Compare(y.to, x.to), cmp.Compare(x.kind, y.kind))
	})
	out := spans[:0]
	for _, s := range spans {
		if n := len(out); n > 0 && s.from < out[n-1].to {
			out[n-1].to = max(out[n-1].to, s.to)
			continue
		}
		out = append(out, s)
	}
	return out
}

func fpRedact(b []byte, spans []fpSpan) []byte {
	var out []byte
	last := 0
	for _, s := range spans {
		out = append(append(out, b[last:s.from]...), fpReplacement(s.kind)...)
		last = s.to
	}
	return append(out, b[last:]...)
}

func fpRead(root *os.Root, f fpFile) ([]byte, error) {
	if f.size > fpMaxReadBytes {
		return nil, errors.New("file exceeds the scan limit")
	}
	h, err := root.Open(f.rel)
	if err != nil {
		return nil, errors.New("file cannot be opened")
	}
	defer h.Close()
	b, err := io.ReadAll(io.LimitReader(h, fpMaxReadBytes+1))
	if err != nil {
		return nil, errors.New("file cannot be read")
	}
	if len(b) > fpMaxReadBytes {
		return nil, errors.New("file exceeds the scan limit")
	}
	return b, nil
}

// fpEachFile reads every regular file of every store and returns how many
// files or directories it could not.
func fpEachFile(roots FootprintRoots, visit func(StoreCategory, *os.Root, string, []byte) error) (int, error) {
	missed := 0
	for _, s := range roots.stores() {
		l := fpList(s.root)
		missed += l.unreadable
		if len(l.files) == 0 {
			continue
		}
		root, err := os.OpenRoot(s.root)
		if err != nil {
			missed += len(l.files)
			continue
		}
		for _, f := range l.files {
			b, err := fpRead(root, f)
			if err != nil {
				missed++
				continue
			}
			if err := visit(s.category, root, f.rel, b); err != nil {
				return missed, errors.Join(err, root.Close())
			}
		}
		if err := root.Close(); err != nil {
			return missed, err
		}
	}
	return missed, nil
}

// ScanMarkers finds markers in the stores' files. With ErrScanIncomplete the
// hits are those of the files it could read.
func ScanMarkers(roots FootprintRoots, customMarkers []string) ([]MarkerHit, error) {
	if err := fpCheckMarkers(customMarkers); err != nil {
		return nil, err
	}
	if err := fpCheckRoots(roots, false); err != nil {
		return nil, err
	}
	var hits []MarkerHit
	missed, err := fpEachFile(roots, func(c StoreCategory, _ *os.Root, rel string, b []byte) error {
		// A file's name can hold a marker too.
		name := string(fpRedact([]byte(rel), fpFind([]byte(rel), customMarkers)))
		for _, s := range fpFind(b, customMarkers) {
			hits = append(hits, MarkerHit{c, name, s.kind, s.from, s.to - s.from})
		}
		return nil
	})
	if err != nil {
		return hits, err
	}
	if missed > 0 {
		return hits, fmt.Errorf("%w: %d entries were not scanned", ErrScanIncomplete, missed)
	}
	return hits, nil
}

// CategoryRedaction counts what was redacted in one store.
type CategoryRedaction struct {
	Category StoreCategory
	Files    int
	Markers  int
}

// RedactionReport counts what RedactMarkers replaced, sorted by category.
type RedactionReport struct {
	Categories   []CategoryRedaction
	TotalFiles   int
	TotalMarkers int
}

// fpReplaceFile writes b over rel through a new file and a rename.
func fpReplaceFile(root *os.Root, rel string, b []byte) (err error) {
	tmp := rel + ".redact-tmp"
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("store: create redaction file: %w", errors.Unwrap(err))
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, root.Remove(tmp))
		}
	}()
	_, werr := f.Write(b)
	if werr == nil {
		werr = syncFull(f)
	}
	if err = errors.Join(werr, f.Close()); err != nil {
		return errors.New("store: write redaction file")
	}
	if err = root.Rename(tmp, rel); err != nil {
		return errors.New("store: replace redacted file")
	}
	return nil
}

// RedactMarkers replaces every marker in the stores' files with its kind.
func RedactMarkers(roots FootprintRoots, customMarkers []string) (RedactionReport, error) {
	var rep RedactionReport
	if err := fpCheckMarkers(customMarkers); err != nil {
		return rep, err
	}
	if err := fpCheckRoots(roots, false); err != nil {
		return rep, err
	}
	byCategory := map[StoreCategory]*CategoryRedaction{}
	for _, s := range roots.stores() {
		byCategory[s.category] = &CategoryRedaction{Category: s.category}
	}
	missed, err := fpEachFile(roots, func(c StoreCategory, root *os.Root, rel string, b []byte) error {
		spans := fpFind(b, customMarkers)
		if len(spans) == 0 {
			return nil
		}
		if err := fpReplaceFile(root, rel, fpRedact(b, spans)); err != nil {
			return err
		}
		byCategory[c].Files++
		byCategory[c].Markers += len(spans)
		return nil
	})
	for _, s := range roots.stores() {
		c := *byCategory[s.category]
		rep.Categories = append(rep.Categories, c)
		rep.TotalFiles += c.Files
		rep.TotalMarkers += c.Markers
	}
	if err != nil {
		return rep, err
	}
	if missed > 0 {
		return rep, fmt.Errorf("%w: %d entries were not redacted", ErrScanIncomplete, missed)
	}
	return rep, nil
}

// LifecycleStage is a step of the first run.

type LifecycleVerification struct {
	Preview             FootprintReport
	PreviewWroteNothing bool
	Inspected           FootprintReport
	BeforeRedactionHits int
	Redaction           RedactionReport
	AfterRedactionHits  int
	DetachBlockedWrites bool
	DetachPreservedData bool
	Purge               PurgeReport
	AfterPurge          FootprintReport
	AfterPurgeHits      int
	Verified            bool
}

// VerifyFirstRunAndPurge runs a whole first run on empty or absent stores with
// seeded synthetic markers, and reports whether each promise held.
func VerifyFirstRunAndPurge(roots FootprintRoots, customMarkers []string) (LifecycleVerification, error) {
	var v LifecycleVerification
	if err := fpCheckMarkers(customMarkers); err != nil {
		return v, err
	}
	if err := fpCheckRoots(roots, true); err != nil {
		return v, err
	}
	before, err := MeasureFootprint(roots)
	if err != nil {
		return v, err
	}
	if before.TotalFiles+before.TotalSkippedSymlinks+before.TotalUnreadable != 0 {
		return v, fmt.Errorf("%w: verification deletes the stores, so they must start empty", ErrRootNotEmpty)
	}
	l := NewFirstRunLifecycle(roots, LifecycleOptions{CustomMarkers: customMarkers})
	if v.Preview, err = l.Preview(); err != nil {
		return v, err
	}
	after, err := MeasureFootprint(roots)
	if err != nil {
		return v, err
	}
	v.PreviewWroteNothing = reflect.DeepEqual(before, after)
	if err := l.Enable(); err != nil {
		return v, err
	}

	seeded := func(s StoreCategory) string {
		return strings.Join(append([]string{
			"store=" + string(s), "sk-synth-0000", "AKIASYNTHETIC0000000", "SYNTH_SECRET_0000",
			"RESTRICTED_MARKER_0000", "PRIVATE_TOKEN_0000",
		}, customMarkers...), "\n") + "\n"
	}
	seed := SessionSeed{
		Graph: seeded(CategoryGraph), Metadata: seeded(CategoryMetadata), Transcript: seeded(CategoryTranscript),
		Export: seeded(CategoryExport), Cache: seeded(CategoryCache),
	}
	inspection, err := l.InspectOneSession("verify", seed)
	if err != nil {
		return v, err
	}
	v.Inspected, v.BeforeRedactionHits = inspection.Footprint, len(inspection.Markers)
	if v.Redaction, err = RedactMarkers(roots, customMarkers); err != nil {
		return v, err
	}
	hits, err := ScanMarkers(roots, customMarkers)
	if err != nil {
		return v, err
	}
	v.AfterRedactionHits = len(hits)

	if err := l.Detach(); err != nil {
		return v, err
	}
	kept, err := MeasureFootprint(roots)
	if err != nil {
		return v, err
	}
	_, werr := l.InspectOneSession("verify-after-detach", seed)
	still, err := MeasureFootprint(roots)
	if err != nil {
		return v, err
	}
	v.DetachBlockedWrites = errors.Is(werr, ErrInvalidTransition) && reflect.DeepEqual(kept, still)
	v.DetachPreservedData = still.TotalFiles >= v.Inspected.TotalFiles

	if v.Purge, err = l.Delete(); err != nil {
		return v, err
	}
	if v.AfterPurge, err = MeasureFootprint(roots); err != nil {
		return v, err
	}
	if hits, err = ScanMarkers(roots, customMarkers); err != nil {
		return v, err
	}
	v.AfterPurgeHits = len(hits)
	v.Verified = v.PreviewWroteNothing && v.BeforeRedactionHits > 0 && v.AfterRedactionHits == 0 &&
		v.DetachBlockedWrites && v.DetachPreservedData && v.Purge.Complete &&
		v.AfterPurge.TotalFiles == 0 && v.AfterPurge.TotalBytes == 0 && v.AfterPurgeHits == 0
	return v, nil
}
