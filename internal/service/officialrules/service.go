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
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	applog "github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/safehttp"
	"github.com/KazuhaHub/passwall-sub-panel/internal/seed"
)

// DefaultIndexURL is the index of the latest release in the rules repository.
const DefaultIndexURL = "https://raw.githubusercontent.com/KazuhaHub/Passwall-Rules/release/v1/index.json"

// The values of the ruleset_update_mode setting.
const (
	// ModeManual shows a newer release and waits for an administrator.
	ModeManual = "manual"
	// ModeAuto fetches, verifies and applies a newer release in the
	// background.
	ModeAuto = "auto"
)

// PassiveCheckInterval is how long a successful check answers the checks
// nobody asked for (an administrator opening the page). The rules repository
// publishes at most daily.
const PassiveCheckInterval = 6 * time.Hour

// PassiveRetryInterval is how long a failed check answers the checks nobody
// asked for. Without it, an origin that cannot be reached would make every
// opening of the page wait for a timeout.
const PassiveRetryInterval = 5 * time.Minute

// SkipRetryInterval is how long the automatic update leaves a release alone
// after it could not take it. Long enough not to repeat a refusal that will
// not change by itself, short enough that one failed write is not for ever.
const SkipRetryInterval = 24 * time.Hour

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
	// Exclusive runs fn under the rule set repository's write lock, so the
	// update cannot land inside a save from the editor. Runs fn directly
	// when nil.
	Exclusive func(fn func())
	// AutoUpdate reports whether releases are taken without anybody asking
	// (the ruleset_update_mode setting). Read at every tick, so the setting
	// takes effect without a restart. Never when nil.
	AutoUpdate func(ctx context.Context) bool
	// Compatible sees the rule set file as installed and as it would be
	// written, and refuses the write by returning an error: the panel checks
	// that no group member or option comes to point at nothing. Asked by
	// every path that writes, and by their previews.
	Compatible func(before, after []byte) error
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
	// AutoSkipped is set while the latest release is one the automatic update
	// tried and could not take; it says why. A person can still try it.
	AutoSkipped *Skipped
}

// Skipped is a release the automatic update does not try again for now.
type Skipped struct {
	Serial int    `json:"serial"`
	Reason string `json:"reason"`
	// RulesSHA256 is the rule set file the release was refused for. A rule
	// set that changed since is a new question.
	RulesSHA256 string `json:"rules_sha256,omitempty"`
	// Until is when the release is tried again whatever happened.
	Until time.Time `json:"until"`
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
	AutoSkipped *Skipped   `json:"auto_skipped,omitempty"`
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
	// The origin serves both files itself. A redirect would take the fetch
	// somewhere the address does not name, possibly off HTTPS: not followed.
	client := *cfg.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.Client = &client
	if cfg.Exclusive == nil {
		cfg.Exclusive = func(fn func()) { fn() }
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
//
// It does not take the service's lock, which a check or an update holds
// while it fetches: the state file is replaced by rename, so a read sees one
// whole state or the other.
func (s *Service) Status() Status {
	return s.status(s.load())
}

// skipped returns the skip that still stands for serial: the same release,
// the same rule set file, and not yet due for another try.
func (s *Service) skipped(st state, serial int) *Skipped {
	k := st.AutoSkipped
	if k == nil || k.Serial != serial || !s.cfg.Now().Before(k.Until) || k.RulesSHA256 != s.rulesSHA256() {
		return nil
	}
	return k
}

// rulesSHA256 is the digest of the installed rule set file, "" when it
// cannot be read.
func (s *Service) rulesSHA256() string {
	raw, err := os.ReadFile(filepath.Join(s.cfg.ConfigDir, "rulesets", "default-rules.yaml"))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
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
	if out.UpdateAvailable {
		out.AutoSkipped = s.skipped(st, st.Latest.Serial)
	}
	return out
}

// Check asks the index which release is the latest. A passive check (nobody
// asked for it) is answered from the last successful one while that is
// younger than PassiveCheckInterval, and from the last failure while that is
// younger than PassiveRetryInterval. A check somebody asked for always asks.
func (s *Service) Check(ctx context.Context, passive bool) (Status, error) {
	if !passive {
		s.mu.Lock()
	} else if !s.mu.TryLock() {
		// A check or an update is in progress: what is known is the answer.
		return s.Status(), nil
	}
	defer s.mu.Unlock()
	st := s.load()
	if passive && s.answered(st) {
		return s.status(st), nil
	}
	st, err := s.check(ctx, st)
	return s.status(st), err
}

// answered reports whether a check nobody asked for is answered by what is
// already known: a recent success, or a recent failure (which is on the
// status).
func (s *Service) answered(st state) bool {
	now := s.cfg.Now()
	if st.LastErrorAt != nil && now.Sub(*st.LastErrorAt) < PassiveRetryInterval {
		return true
	}
	return st.LastError == "" && st.CheckedAt != nil && now.Sub(*st.CheckedAt) < PassiveCheckInterval
}

func (s *Service) check(ctx context.Context, st state) (state, error) {
	latest, err := s.fetchIndex(ctx)
	// The floor is the build's own release, which is known to be real. What an
	// earlier index said is not: its file may never have been checked, and
	// holding later indexes to it would let one bad index block every update.
	// Rules never go back in any case; seed.ApplyOfficialRules sees to that.
	if embedded := seed.EmbeddedOfficialRulesSerial(); err == nil && latest.Serial < embedded {
		err = fmt.Errorf("the index names release %d, older than release %d this build carries", latest.Serial, embedded)
	}
	if err != nil {
		return s.failed(ctx, st, err), err
	}
	now := s.cfg.Now()
	st.Latest, st.CheckedAt, st.LastError, st.LastErrorAt = latest, &now, "", nil
	s.save(st)
	return st, nil
}

// failed records why a check or an update failed. A request that went away
// (the page was closed) says nothing about the origin and is not recorded.
func (s *Service) failed(ctx context.Context, st state, err error) state {
	if ctx.Err() != nil {
		return st
	}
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
	result, st, err := s.take(ctx, st, dryRun)
	return UpdateResult{OfficialRulesResult: result, Status: s.status(st)}, err
}

// ErrBusy is returned by Replace while a check or an update is in progress.
var ErrBusy = errors.New("an update of the official rules is in progress; try again in a moment")

// Replace puts edited rules back to the official ones, on an administrator's
// request: the rule body becomes the release this build carries, and
// everything else of the rule set stays (seed.ReplaceWithOfficialRules). It
// asks nobody, so it works with the rules repository out of reach; the
// ordinary update then takes the rule set on from there.
//
// expect is the InstalledSHA256 of the preview the administrator confirmed:
// a rule set that changed since is left alone. A replacement does not wait
// for a fetch in progress (ErrBusy): the click is answered at once.
func (s *Service) Replace(_ context.Context, dryRun bool, expect string) (UpdateResult, error) {
	if !s.mu.TryLock() {
		return UpdateResult{Status: s.Status()}, ErrBusy
	}
	defer s.mu.Unlock()
	var result seed.OfficialRulesResult
	var err error
	apply := func() {
		result, err = seed.ApplyOfficialRulesWith(s.cfg.ConfigDir, seed.EmbeddedOfficialRules(), seed.OfficialRulesOptions{
			DryRun: dryRun, ReplaceEdited: true, ExpectSHA256: expect, Check: s.cfg.Compatible,
		})
	}
	if dryRun {
		apply()
	} else {
		s.cfg.Exclusive(apply)
	}
	if err == nil && result.Written && s.cfg.Invalidate != nil {
		s.cfg.Invalidate()
	}
	return UpdateResult{OfficialRulesResult: result, Status: s.status(s.load())}, err
}

// take fetches the latest release and hands it to seed.ApplyOfficialRules.
func (s *Service) take(ctx context.Context, st state, dryRun bool) (seed.OfficialRulesResult, state, error) {
	body, err := s.fetchRelease(ctx, st.Latest)
	if err != nil {
		// The index named a release that is not there, or not what it says:
		// it is not the latest release of anything.
		st.Latest = nil
		return seed.OfficialRulesResult{}, s.failed(ctx, st, err), err
	}
	var result seed.OfficialRulesResult
	apply := func() {
		result, err = seed.ApplyOfficialRulesWith(s.cfg.ConfigDir, body, seed.OfficialRulesOptions{DryRun: dryRun, Check: s.cfg.Compatible})
	}
	if dryRun {
		apply()
	} else {
		s.cfg.Exclusive(apply)
	}
	if err != nil {
		return result, s.failed(ctx, st, err), err
	}
	if result.Written {
		if st.AutoSkipped != nil {
			st.AutoSkipped = nil
			s.save(st)
		}
		if s.cfg.Invalidate != nil {
			s.cfg.Invalidate()
		}
	}
	return result, st, nil
}

// AutoTick is one pass of the background loop. In automatic mode it looks
// for a newer release as often as a passive check would, and takes it when
// the installed rules are still official.
//
// A release that could not be taken (it would lose group settings, its file
// is not what the index says, the rule set cannot be written) is left alone
// for SkipRetryInterval, or until the rule set file changes or a later
// release comes: repeating the attempt every tick would only repeat the
// download and the log line. The reason is on the status meanwhile; a person
// can still try. Edited rules are never replaced, so for them nobody is
// asked at all.
func (s *Service) AutoTick(ctx context.Context) {
	if s.cfg.AutoUpdate == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Read under the lock: a tick that waited for a check in progress acts
	// on the mode as it is now.
	if !s.cfg.AutoUpdate(ctx) {
		return
	}
	installed := seed.InspectOfficialRules(s.cfg.ConfigDir)
	if !installed.Official {
		return
	}
	st := s.load()
	if !s.answered(st) {
		var err error
		if st, err = s.check(ctx, st); err != nil {
			return // on the status
		}
	}
	if st.Latest == nil || st.Latest.Serial <= installed.Serial {
		return
	}
	serial := st.Latest.Serial
	if s.skipped(st, serial) != nil {
		return
	}
	// The file the attempt is about, read before it: a refusal names it.
	rules := s.rulesSHA256()
	result, st, err := s.take(ctx, st, false)
	if result.Written {
		applog.Info("official rules: updated automatically", "from", result.From, "to", result.To)
		return
	}
	reason := result.Detail
	if err != nil {
		reason = err.Error()
	} else if reason == "" {
		reason = string(result.Outcome)
	}
	if ctx.Err() != nil {
		return // shutting down says nothing about the release
	}
	// A refusal stands for the long interval; a failure (the file could not
	// be fetched or was not what the index says) may be the network's, and
	// is tried again as soon as a check would be.
	wait := SkipRetryInterval
	if err != nil {
		wait = PassiveCheckInterval
	}
	st.AutoSkipped = &Skipped{Serial: serial, Reason: reason, RulesSHA256: rules, Until: s.cfg.Now().Add(wait)}
	s.save(st)
	applog.Warn("official rules: automatic update not applied", "serial", serial, "reason", reason)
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
