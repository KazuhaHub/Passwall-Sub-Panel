// Package officialrules brings releases of the official rule set into a
// running panel, so that new rules do not wait for a new build.
//
// The rules are maintained in the rules repository, which publishes each
// release on its `release` branch: an index naming the latest release, and the
// release file itself, a complete rule set file that carries its own serial
// and the digests of its rules (see internal/seed/official_rules.go). The
// build embeds one release; this package fetches later ones.
//
// What a release may change is decided by seed.ApplyOfficialRules, the same
// code that takes the embedded release at start: rules that are still an
// official release are replaced, every other field of the rule set stays, and
// edited rules are never touched. This package only gets the release here and
// proves it is the file the index names.
//
// A release is trusted as far as HTTPS to its origin and the SHA-256 in the
// index go. There is no signature. Nothing here runs at start or on the
// subscription path: a failed fetch is a line on the status and nothing else.
package officialrules

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/safehttp"
	"github.com/KazuhaHub/passwall-sub-panel/internal/seed"
)

// DefaultIndexURL is the index of the latest release in the rules repository.
const DefaultIndexURL = "https://raw.githubusercontent.com/KazuhaHub/Passwall-Rules/release/v1/index.json"

// PassiveCheckInterval is how long a successful check answers the checks
// nobody asked for (an administrator opening the page). The rules repository
// publishes at most daily.
const PassiveCheckInterval = 6 * time.Hour

const (
	indexFormat     = 1
	maxIndexBytes   = 1 << 20
	maxReleaseBytes = 8 << 20
	fetchTimeout    = 30 * time.Second
)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Config is what the service needs from the panel.
type Config struct {
	ConfigDir string
	DataDir   string
	// IndexURL is DefaultIndexURL when empty.
	IndexURL string
	// Client is the guarded client when nil.
	Client *http.Client
	// Invalidate drops rendered subscriptions after the rules changed.
	Invalidate func()
	Now        func() time.Time
}

// Release is a release as its index describes it.
type Release struct {
	Serial     int    `json:"serial"`
	ReleasedAt string `json:"released_at,omitempty"`
	Rules      int    `json:"rules,omitempty"`
	SHA256     string `json:"sha256"`
	File       string `json:"file"`
	Size       int    `json:"size"`
}

// Status is everything the page shows.
type Status struct {
	Installed      seed.InstalledOfficialRules
	EmbeddedSerial int
	// Latest is the newest release an index has named; nil before any check.
	Latest *Release
	// CheckedAt is the last check that reached the index.
	CheckedAt *time.Time
	// LastError is why the last check or update failed; empty after a
	// success.
	LastError   string
	LastErrorAt *time.Time
	// UpdateAvailable: the installed rules are official and older than Latest.
	UpdateAvailable bool
}

// UpdateResult is what an update did, or would do.
type UpdateResult struct {
	seed.OfficialRulesResult
	Status Status
}

type state struct {
	Latest      *Release   `json:"latest,omitempty"`
	CheckedAt   *time.Time `json:"checked_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
}

// Service is safe for concurrent use; checks and updates run one at a time.
type Service struct {
	cfg Config
	mu  sync.Mutex
}

func New(cfg Config) *Service {
	if cfg.IndexURL == "" {
		cfg.IndexURL = DefaultIndexURL
	}
	if cfg.Client == nil {
		cfg.Client = safehttp.NewClient(fetchTimeout)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}

func (s *Service) dir() string       { return filepath.Join(s.cfg.DataDir, "rulesets-official") }
func (s *Service) statePath() string { return filepath.Join(s.dir(), "state.json") }

func (s *Service) load() state {
	var st state
	if raw, err := os.ReadFile(s.statePath()); err == nil {
		_ = json.Unmarshal(raw, &st) // an unreadable state is an empty one
	}
	return st
}

func (s *Service) save(st state) {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return
	}
	// Best effort: a state that cannot be kept costs one more check.
	if os.MkdirAll(s.dir(), 0o755) != nil {
		return
	}
	tmp := s.statePath() + ".tmp"
	if os.WriteFile(tmp, raw, 0o644) == nil {
		_ = os.Rename(tmp, s.statePath())
	}
}

// Status reads what is installed and what was last seen. It asks nobody.
func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status(s.load())
}

func (s *Service) status(st state) Status {
	out := Status{
		Installed:      seed.InspectOfficialRules(s.cfg.ConfigDir),
		EmbeddedSerial: seed.EmbeddedOfficialRulesSerial(),
		Latest:         st.Latest,
		CheckedAt:      st.CheckedAt,
		LastError:      st.LastError,
		LastErrorAt:    st.LastErrorAt,
	}
	out.UpdateAvailable = out.Installed.Official && st.Latest != nil && st.Latest.Serial > out.Installed.Serial
	return out
}

// Check asks the index which release is the latest. A passive check (nobody
// asked for it) is answered from the last successful one while that is
// younger than PassiveCheckInterval. A failed check is recorded and is not a
// check: it does not delay the next one.
func (s *Service) Check(ctx context.Context, passive bool) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.load()
	if passive && st.CheckedAt != nil && s.cfg.Now().Sub(*st.CheckedAt) < PassiveCheckInterval {
		return s.status(st), nil
	}
	st, err := s.check(ctx, st)
	return s.status(st), err
}

func (s *Service) check(ctx context.Context, st state) (state, error) {
	latest, err := s.fetchIndex(ctx)
	if err == nil && st.Latest != nil && latest.Serial < st.Latest.Serial {
		// A stale mirror, or an origin put back: never offer older rules as
		// the latest.
		err = fmt.Errorf("the index names release %d, older than release %d seen before", latest.Serial, st.Latest.Serial)
	}
	if err != nil {
		return s.failed(st, err), err
	}
	now := s.cfg.Now()
	st.Latest, st.CheckedAt, st.LastError, st.LastErrorAt = latest, &now, "", nil
	s.save(st)
	return st, nil
}

func (s *Service) failed(st state, err error) state {
	now := s.cfg.Now()
	st.LastError, st.LastErrorAt = err.Error(), &now
	s.save(st)
	return st
}

// Update checks for the latest release and takes it into the installed rule
// set. With dryRun it reports what taking it would do and writes nothing.
//
// The error is a release that could not be fetched or does not hold together;
// rules that are edited, current or otherwise not replaced are an outcome.
func (s *Service) Update(ctx context.Context, dryRun bool) (UpdateResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.check(ctx, s.load())
	if err != nil {
		return UpdateResult{Status: s.status(st)}, err
	}
	body, err := s.fetchRelease(ctx, st.Latest)
	if err != nil {
		st = s.failed(st, err)
		return UpdateResult{Status: s.status(st)}, err
	}
	result, err := seed.ApplyOfficialRules(s.cfg.ConfigDir, body, dryRun)
	if err != nil {
		st = s.failed(st, err)
		return UpdateResult{Status: s.status(st)}, err
	}
	if result.Written && s.cfg.Invalidate != nil {
		s.cfg.Invalidate()
	}
	return UpdateResult{OfficialRulesResult: result, Status: s.status(st)}, nil
}

func (s *Service) fetchIndex(ctx context.Context) (*Release, error) {
	raw, err := s.get(ctx, s.cfg.IndexURL, maxIndexBytes)
	if err != nil {
		return nil, err
	}
	var index struct {
		Format int `json:"format"`
		Release
	}
	if err := json.Unmarshal(raw, &index); err != nil {
		return nil, fmt.Errorf("the index is not JSON: %w", err)
	}
	switch {
	case index.Format != indexFormat:
		return nil, fmt.Errorf("the index has format %d, this panel reads format %d", index.Format, indexFormat)
	case index.Serial < 1:
		return nil, fmt.Errorf("the index has serial %d", index.Serial)
	// The archive copy never changes; default-rules.yaml beside the index
	// moves with every release. Nothing else is fetched on an index's word.
	case index.File != fmt.Sprintf("archive/default-rules-%d.yaml", index.Serial):
		return nil, fmt.Errorf("the index names the file %q", index.File)
	case !sha256Hex.MatchString(index.SHA256):
		return nil, fmt.Errorf("the index has no SHA-256")
	case index.Size < 1 || index.Size > maxReleaseBytes:
		return nil, fmt.Errorf("the index gives the size %d", index.Size)
	}
	return &index.Release, nil
}

// fetchRelease returns the release file the index names, proven to be that
// file: its size, its SHA-256, and the serial it carries itself.
func (s *Service) fetchRelease(ctx context.Context, release *Release) ([]byte, error) {
	cache := filepath.Join(s.dir(), "release.yaml")
	body, err := os.ReadFile(cache)
	cached := err == nil && fmt.Sprintf("%x", sha256.Sum256(body)) == release.SHA256
	if !cached {
		base, err := url.Parse(s.cfg.IndexURL)
		if err != nil {
			return nil, fmt.Errorf("parse the index address: %w", err)
		}
		at, err := base.Parse(release.File)
		if err != nil {
			return nil, fmt.Errorf("parse the release address: %w", err)
		}
		if body, err = s.get(ctx, at.String(), maxReleaseBytes); err != nil {
			return nil, err
		}
	}
	if len(body) != release.Size {
		return nil, fmt.Errorf("release %d is %d bytes, the index says %d", release.Serial, len(body), release.Size)
	}
	if sum := fmt.Sprintf("%x", sha256.Sum256(body)); sum != release.SHA256 {
		return nil, fmt.Errorf("release %d hashes to %s, the index says %s", release.Serial, sum, release.SHA256)
	}
	serial, err := seed.OfficialRulesSerial(body)
	if err != nil {
		return nil, fmt.Errorf("release %d: %w", release.Serial, err)
	}
	if serial != release.Serial {
		return nil, fmt.Errorf("the file of release %d carries serial %d", release.Serial, serial)
	}
	if !cached && os.MkdirAll(s.dir(), 0o755) == nil {
		// Kept so a dry run and the update after it fetch once.
		if os.WriteFile(cache+".tmp", body, 0o644) == nil {
			_ = os.Rename(cache+".tmp", cache)
		}
	}
	return body, nil
}

func (s *Service) get(ctx context.Context, address string, limit int64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", address, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: HTTP %d", address, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", address, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", address, limit)
	}
	return body, nil
}
