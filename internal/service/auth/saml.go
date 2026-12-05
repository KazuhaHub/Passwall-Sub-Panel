package auth

import (
	"context"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/crewjam/saml"

	"github.com/KazuhaHub/passwall-sub-panel/internal/config"
	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/safego"
	"github.com/KazuhaHub/passwall-sub-panel/internal/pkg/samlguard"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// The replay record's window, in two parts.
//
// samlReplayFloor covers an assertion that carries neither a Conditions window nor
// a SubjectConfirmationData one. crewjam would already have rejected such an
// assertion, so this exists only so the record is not immediately collectable.
//
// samlReplayExpiryMargin sits on top of crewjam's own MaxClockSkew. It is a named
// constant rather than a literal because it is half of an equality: the
// replacement line computes the same window from the same inputs, and a drift
// would silently reopen a replay window on one side of the switch.
const (
	samlReplayFloor        = 5 * time.Minute
	samlReplayExpiryMargin = time.Minute
)

// samlReplayExpiry computes how long an assertion's ID must be remembered: the
// LATEST of its Conditions.NotOnOrAfter and every SubjectConfirmationData's
// NotOnOrAfter — crewjam enforces both, so an attacker gets the benefit of
// whichever is later — plus crewjam's clock skew, since it accepts the assertion
// until NotOnOrAfter+skew, plus the margin.
//
// Missing only one of the two windows is the case the previous implementation got
// wrong: it read Conditions alone, so an assertion whose SubjectConfirmationData
// outlived its Conditions would have its record expire while crewjam would still
// accept a second presentation (ADR 0036 D4).
func samlReplayExpiry(a *saml.Assertion, now time.Time) time.Time {
	latest := now.Add(samlReplayFloor)
	if a.Conditions != nil && !a.Conditions.NotOnOrAfter.IsZero() && a.Conditions.NotOnOrAfter.After(latest) {
		latest = a.Conditions.NotOnOrAfter
	}
	if a.Subject != nil {
		for _, sc := range a.Subject.SubjectConfirmations {
			if sc.SubjectConfirmationData != nil && !sc.SubjectConfirmationData.NotOnOrAfter.IsZero() &&
				sc.SubjectConfirmationData.NotOnOrAfter.After(latest) {
				latest = sc.SubjectConfirmationData.NotOnOrAfter
			}
		}
	}
	return latest.Add(saml.MaxClockSkew).Add(samlReplayExpiryMargin)
}

// ErrSAMLAssertionReplayed marks a Response whose assertion ID the durable set
// has already consumed inside its validity window. It is deliberately NOT a
// domain.ErrUnavailable: a replay is an attack signal an operator should alert
// on, an unavailable store is an outage signal to fix, and folding them
// together would make both unreadable.
var ErrSAMLAssertionReplayed = errors.New("saml: assertion already consumed")

// SAMLService is a thin wrapper around crewjam/saml's ServiceProvider that
// exposes only what the panel's HTTP handlers need: AuthnRequest URL,
// Response parsing, SP metadata, and admin-group resolution.
//
// IdP metadata is fetched at construction time and refreshed periodically
// by StartMetadataRefresh so IdP-side certificate rotations are picked up
// without restarting the panel.
type SAMLService struct {
	mu sync.RWMutex
	// applyMu serializes configuration applications. It is deliberately NOT mu:
	// mu guards the pointer swap and must never be held across an IdP metadata
	// fetch, or every login would queue behind the network. Holding applyMu across
	// build-then-publish is what makes generation numbers strictly increasing and
	// keeps a slow build from landing after a newer configuration.
	applyMu sync.Mutex
	// snap is the current immutable generation of runtime state. A request reads
	// it ONCE and works from that value, so a configuration change mid-flight
	// cannot pair one generation's trust anchor with another's mapping rules
	// (ADR 0036 D6). It is replaced wholesale, never mutated in place.
	snap *samlSnapshot
	// replayStore is the durable consumed-assertion set and the ONLY replay
	// authority. crewjam/saml validates NotBefore / NotOnOrAfter and the
	// signature but keeps no consumed-ID set of its own, and a process-local one
	// cannot answer "has this assertion been used before" across a restart or a
	// second instance — so it is not kept as a fallback (ADR 0036 D1). Wired by
	// SetReplayStore at startup; nil means every login is refused rather than
	// silently unchecked.
	replayStore ports.SAMLReplayRepo
	// requestStore is the durable record of logins this panel started. It is what
	// makes "we began this login, in this browser, under this configuration" a
	// server-side fact rather than a claim RelayState makes about itself
	// (ADR 0036 D2). Wired by SetSAMLRequestStore; nil refuses every login.
	requestStore ports.SAMLRequestRepo
	// clockFn is the clock, injectable so the replay-window branches can be tested
	// at their boundaries rather than only around the current instant.
	clockFn func() time.Time
	// configRepo lets SaveConfig persist and apply under one lock. Optional: a
	// service built without it can still Reload a configuration the caller
	// persisted itself, which is what the tests and the boot path do.
	configRepo ports.SAMLConfigRepo
}

// samlSnapshot is one generation of SAML runtime state. cfg and sp are published
// together or not at all — the invariant D6 exists for is that a new set of
// mapping rules is never paired with an old trust anchor, or the reverse.
type samlSnapshot struct {
	cfg    *config.SAMLConfig
	digest string
	// generation increments on every application of a configuration. A metadata
	// refresh carries the generation it started under, so a slow response for a
	// configuration the admin has since replaced cannot publish itself.
	generation uint64
	sp         *saml.ServiceProvider
}

// enabled reports whether this generation can serve a login at all. A generation
// whose provider failed to build is disabled rather than falling back to an
// earlier one.
func (g *samlSnapshot) enabled() bool {
	return g != nil && g.cfg != nil && g.cfg.Enabled && g.sp != nil && g.sp.IDPMetadata != nil
}

// now reads the clock, defaulting to the wall clock when none is injected.
func (s *SAMLService) now() time.Time {
	if s != nil && s.clockFn != nil {
		return s.clockFn()
	}
	return time.Now()
}

// snapshot returns the current generation. Callers must take it once and use
// that value for the whole operation.
func (s *SAMLService) snapshot() *samlSnapshot {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap
}

// SetReplayStore installs the durable replay set. Wired in app startup once the
// repositories exist, and REQUIRED whenever SAML is enabled: leaving it unset
// refuses every login rather than degrading to process-local protection.
func (s *SAMLService) SetReplayStore(r ports.SAMLReplayRepo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.replayStore = r
}

// assertNotConsumed records the assertion ID and returns nil only when the
// login may proceed. Three outcomes, three classes:
//
//	nil                        — not seen before; the assertion is now recorded
//	ErrSAMLAssertionReplayed   — already used inside its window (an attack signal)
//	domain.ErrUnavailable      — the question could not be answered (an outage signal)
//
// It returns an error rather than a bool deliberately. A bool has a fail-open
// spelling, and for a replay check the fail-open direction is an accepted
// replay, so the shape of the return value is part of the control (ADR 0036 D1).
func (s *SAMLService) assertNotConsumed(ctx context.Context, id string, expiresAt, now time.Time) error {
	s.mu.RLock()
	store := s.replayStore
	s.mu.RUnlock()
	if store == nil {
		// Answer "unavailable", never "not seen". A missing store is an assembly
		// error, and with no durable set there is no answer that survives a
		// restart — so there is no safe answer at all.
		return fmt.Errorf("%w: no durable assertion-replay store is configured", domain.ErrUnavailable)
	}
	seen, err := store.SeenOrAdd(ctx, id, expiresAt, now)
	if err != nil {
		// Propagate as its own class and do NOT consult anything process-local.
		// A fallback here would leave a database outage indistinguishable from
		// normal operation while quietly downgrading replay protection to one
		// process, which is exactly the trade ADR 0036 D1 reverses.
		return fmt.Errorf("%w: replay store: %w", domain.ErrUnavailable, err)
	}
	if seen {
		return ErrSAMLAssertionReplayed
	}
	return nil
}

// NewSAML constructs the service. If cfg.Enabled is false, the returned
// service reports Enabled() false and whose other methods return errors. If IdP
// metadata cannot be fetched at construction, the first generation exists with
// no provider and stays disabled until StartMetadataRefresh succeeds.
func NewSAML(cfg *config.SAMLConfig) (*SAMLService, error) {
	s := &SAMLService{snap: &samlSnapshot{cfg: cfg, digest: SAMLConfigDigest(cfg), generation: 1}}
	if cfg == nil || !cfg.Enabled {
		return s, nil
	}
	sp, err := buildProvider(context.Background(), cfg)
	if err != nil {
		// The generation exists but carries no provider: SAML is unusable until a
		// refresh succeeds. It is recorded as exactly that rather than as a
		// configuration with a stale provider.
		log.Warn("saml: initial provider build failed, will retry on metadata refresh", "err", err)
		return s, nil
	}
	s.snap.sp = sp
	return s, nil
}

// buildProvider fetches the IdP metadata and constructs a provider from one
// configuration. It touches no service state, which is what lets Reload build a
// candidate outside the lock and publish it only if it succeeded.
func buildProvider(ctx context.Context, cfg *config.SAMLConfig) (*saml.ServiceProvider, error) {
	idpMeta, err := fetchIDPMetadata(ctx, cfg.IDP.MetadataURL)
	if err != nil {
		return nil, fmt.Errorf("fetch IdP metadata: %w", err)
	}
	return newProvider(cfg, idpMeta)
}

// newProvider is the pure half: it parses the SP key material and assembles the
// provider from an already-fetched metadata document. No I/O, so it is safe to
// call while holding a lock, which the metadata-refresh retry path relies on.
func newProvider(cfg *config.SAMLConfig, idpMeta *saml.EntityDescriptor) (*saml.ServiceProvider, error) {
	if cfg == nil {
		return nil, fmt.Errorf("saml config not set")
	}
	certPEM := []byte(cfg.SP.CertPEM)
	keyPEM := []byte(cfg.SP.KeyPEM)
	if len(certPEM) == 0 || len(keyPEM) == 0 {
		return nil, fmt.Errorf("SP cert/key PEM not provided")
	}
	keyPair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, fmt.Errorf("parse SP keypair: %w", err)
	}
	if len(keyPair.Certificate) == 0 {
		return nil, fmt.Errorf("SP cert has no entries")
	}
	leaf, err := x509.ParseCertificate(keyPair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse SP cert: %w", err)
	}
	priv, ok := keyPair.PrivateKey.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("SP private key must be RSA")
	}
	acsURL, err := url.Parse(cfg.SP.ACSURL)
	if err != nil {
		return nil, fmt.Errorf("parse ACS URL: %w", err)
	}

	return &saml.ServiceProvider{
		EntityID:    cfg.SP.EntityID,
		Key:         priv,
		Certificate: leaf,
		AcsURL:      *acsURL,
		IDPMetadata: idpMeta,
		// crewjam/saml defaults AuthnNameIDFormat to "transient" when
		// unset — meaning every AuthnRequest forces a random one-shot
		// NameID. Entra honours the SP-requested format over its admin
		// UI configuration, so the IdP-side "Email address" / source =
		// user.userprincipalname setting is silently ignored and every
		// login gets a fresh hash that doesn't match any user row.
		//
		// UnspecifiedNameIDFormat is special-cased in crewjam: it emits
		// NO Format attribute on the NameIDPolicy element at all, which
		// lets the IdP fall back to its admin-configured default. With
		// Entra that means the NameID format from Attributes & Claims
		// (typically Email Address sourced from user.userprincipalname)
		// is what we get — a stable, human-readable UPN.
		AuthnNameIDFormat: saml.UnspecifiedNameIDFormat,
	}, nil
}

// Enabled reports whether the current generation can serve a login: SAML is
// configured AND its provider is built with a usable IdP metadata document.
func (s *SAMLService) Enabled() bool { return s.snapshot().enabled() }

// SetConfigRepo installs the configuration repository, which lets SaveConfig
// persist and apply under one lock.
func (s *SAMLService) SetConfigRepo(r ports.SAMLConfigRepo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.configRepo = r
}

// SaveConfig persists a configuration and applies it as ONE serialized operation.
//
// The candidate provider is built BEFORE anything is published, and the publish
// is a single pointer swap, so a build failure cannot leave the new mapping rules
// beside the old trust anchor. A failed build produces a generation with no
// provider at all, which means SAML is simply unusable until it is fixed. That is
// the deliberate direction: a temporarily dead SSO is recoverable, an assertion
// validated against one trust anchor and mapped by another set of rules is not
// (ADR 0036 D6).
//
// A disabled or unusable configuration still replaces the stored one, and is
// still persisted: an admin must always be able to switch SSO off, or to replace
// broken values, without the new values having to be valid first.
//
// Two callers that each did Save-then-Reload could interleave: A persists v1, B
// persists v2, B applies v2, A applies v1 — leaving the database on v2 while the
// running process serves v1, so the panel would apply older rules than it stores
// until the next save or restart. Holding applyMu across both steps removes that
// ordering entirely (ADR 0036 D6).
//
// saved and applyErr are separate on purpose: the API contract already
// distinguishes them, because a configuration that persisted but whose provider
// cannot be built is exactly the state an admin has to be told about — and it is
// not a failed save.
func (s *SAMLService) SaveConfig(ctx context.Context, cfg *config.SAMLConfig) (saved bool, applyErr error) {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()

	s.mu.RLock()
	repo := s.configRepo
	s.mu.RUnlock()
	if repo == nil {
		return false, fmt.Errorf("saml: no configuration repository is wired")
	}
	if err := repo.Save(ctx, cfg); err != nil {
		return false, err
	}
	return true, s.applyLocked(ctx, cfg)
}

// applyLocked builds the candidate provider and publishes it. The caller holds
// applyMu, which is what makes build-then-publish look atomic to readers.
func (s *SAMLService) applyLocked(ctx context.Context, cfg *config.SAMLConfig) error {
	var (
		sp  *saml.ServiceProvider
		err error
	)
	if cfg != nil && cfg.Enabled {
		sp, err = buildProvider(ctx, cfg)
	}
	s.publish(&samlSnapshot{cfg: cfg, digest: SAMLConfigDigest(cfg), sp: sp})
	return err
}

// publish swaps in a new generation. Callers hold applyMu, so a generation number
// allocated here is strictly increasing even under concurrent saves.
func (s *SAMLService) publish(snap *samlSnapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap.generation = s.snap.generation + 1
	s.snap = snap
}

// StartMetadataRefresh launches a goroutine that re-fetches the IdP
// metadata at the configured interval. Recovers from transient failures
// of the initial fetch by retrying here. Reads s.cfg on every tick so
// Reload() can change the IdP metadata URL or disable SSO entirely.
func (s *SAMLService) StartMetadataRefresh(ctx context.Context, wg ...*sync.WaitGroup) {
	if s == nil {
		return
	}
	if len(wg) > 0 && wg[0] != nil {
		wg[0].Add(1)
	}
	go func() {
		defer safego.Recover("saml.metadataRefresh")
		if len(wg) > 0 && wg[0] != nil {
			defer wg[0].Done()
		}
		// The interval read and the refresh are each shielded per iteration
		// (safego.Guard): a panic while reading the configuration or parsing a
		// fetched IdP document is logged and the loop waits for its next interval
		// (24h if the read panicked), instead of ending and leaving the IdP's
		// certificate rotation unseen until a restart.
		guard := safego.NewGuard("saml.metadataRefresh")
		intervalGuard := safego.NewGuard("saml.metadataRefresh/interval")
		for {
			interval := 24 * time.Hour
			intervalGuard.Run(func() {
				snap := s.snapshot()
				if snap != nil && snap.cfg != nil && snap.cfg.IDP.MetadataRefreshInterval > 0 {
					interval = snap.cfg.IDP.MetadataRefreshInterval
				}
			})
			// Floor at 1 minute so a misconfigured tiny interval (or a
			// finger-slip in the admin UI) can't turn the panel into an
			// IdP metadata DoSer. Real-world IdP metadata changes maybe
			// once on a cert rotation; 1m is already way more eager
			// than necessary and a comfortable lower bound.
			if interval < time.Minute {
				interval = time.Minute
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}

			guard.Run(func() {
				// Re-read: Reload() may have changed the metadata URL or disabled SSO
				// while this goroutine was waiting.
				snap := s.snapshot()
				if snap == nil || snap.cfg == nil || !snap.cfg.Enabled {
					return
				}
				meta, err := fetchIDPMetadata(ctx, snap.cfg.IDP.MetadataURL)
				if err != nil {
					log.Warn("saml: idp metadata refresh failed", "err", err)
					return
				}
				if s.commitMetadataRefresh(snap, meta) {
					log.Info("saml: idp metadata refreshed")
				}
			})
		}
	}()
}

// commitMetadataRefresh installs a refreshed IdP metadata document into the
// generation the fetch was started under, and reports whether it was applied.
//
// It refuses two things. It will not publish into a generation that is no longer
// current — a slow response for a URL the admin has since changed must not
// resurrect the old configuration. And it will not patch a generation whose
// provider is missing: that generation's build failed, so this refresh is the
// retry, and the rebuild goes through newProvider with the SAME configuration
// under applyMu rather than fetching a second time and racing a save.
//
// A refresh of an unchanged configuration deliberately does NOT bump the
// generation or change the digest. The trust anchor rotated; the rules did not,
// so logins already in flight on this snapshot keep working.
func (s *SAMLService) commitMetadataRefresh(started *samlSnapshot, meta *saml.EntityDescriptor) bool {
	s.applyMu.Lock()
	defer s.applyMu.Unlock()

	s.mu.Lock()
	current := s.snap
	if current == nil || current.generation != started.generation || current.cfg != started.cfg {
		s.mu.Unlock()
		return false
	}
	if current.sp != nil {
		// Copy the provider rather than mutating it: readers hold their snapshot
		// without the lock and would otherwise race on the library's internals.
		replaced := *current.sp
		replaced.IDPMetadata = meta
		s.snap = &samlSnapshot{cfg: current.cfg, digest: current.digest, sp: &replaced, generation: current.generation}
		s.mu.Unlock()
		return true
	}
	cfg := current.cfg
	s.mu.Unlock()

	sp, err := newProvider(cfg, meta)
	if err != nil {
		log.Warn("saml: provider rebuild failed", "err", err)
		return false
	}
	s.publish(&samlSnapshot{cfg: cfg, digest: SAMLConfigDigest(cfg), sp: sp})
	return true
}

// IDPMetadataSummary is a small read-only view the admin UI uses to verify
// that an IdP metadata URL parses and points at the intended directory.
type IDPMetadataSummary struct {
	EntityID         string     `json:"entity_id"`
	NumSigningCerts  int        `json:"num_signing_certs"`
	SigningCertExpAt *time.Time `json:"signing_cert_expires_at,omitempty"`
}

// FetchIDPMetadataSummary fetches the given URL, parses it as SAML metadata,
// and returns a small summary suitable for an admin UI to confirm the URL
// reaches the intended IdP. Does NOT mutate any stored configuration.
func FetchIDPMetadataSummary(ctx context.Context, metadataURL string) (*IDPMetadataSummary, error) {
	ed, err := fetchIDPMetadata(ctx, metadataURL)
	if err != nil {
		return nil, err
	}
	out := &IDPMetadataSummary{EntityID: ed.EntityID}
	// Walk every IDPSSODescriptor's signing key descriptors. Pick the
	// expiry farthest into the future so a rotation in progress (old +
	// new cert both present) shows as healthy rather than near-expired.
	for _, idp := range ed.IDPSSODescriptors {
		for _, kd := range idp.KeyDescriptors {
			if kd.Use != "" && kd.Use != "signing" {
				continue
			}
			out.NumSigningCerts++
			for _, x509 := range kd.KeyInfo.X509Data.X509Certificates {
				if cert, err := parseX509FromBase64(x509.Data); err == nil {
					if out.SigningCertExpAt == nil || cert.NotAfter.After(*out.SigningCertExpAt) {
						t := cert.NotAfter
						out.SigningCertExpAt = &t
					}
				}
			}
		}
	}
	return out, nil
}

func parseX509FromBase64(raw string) (*x509.Certificate, error) {
	// IdP metadata X.509 blobs are base64 with embedded whitespace; the
	// stdlib base64.StdEncoding rejects whitespace, so strip it first.
	clean := strings.Map(func(r rune) rune {
		if r == ' ' || r == '\n' || r == '\r' || r == '\t' {
			return -1
		}
		return r
	}, raw)
	der, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(der)
}

// metadataMaxBytes caps how much XML we'll buffer from an admin-supplied
// IdP metadata URL. Real-world IdP metadata is ≤ ~80 KiB even with a
// dozen certs; 4 MiB gives generous margin while still neutralising a
// hostile / runaway URL that streams gigabytes.
const metadataMaxBytes = 4 << 20

// metadataHTTPClient is the dedicated HTTP client used for IdP metadata
// fetches. Hard 15 s timeout (independent of ctx, so a hung server can't
// wedge the metadata-refresh goroutine), and a dialer that blocks
// loopback/link-local/metadata-endpoint targets (newSafeHTTPClient) as
// SSRF defense-in-depth on the admin-supplied URL.
var metadataHTTPClient = newSafeHTTPClient(15 * time.Second)

func fetchIDPMetadata(ctx context.Context, metaURL string) (*saml.EntityDescriptor, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, metaURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := metadataHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %s fetching idp metadata", resp.Status)
	}
	// Wrap the body in a size-capped reader so a 10 GiB blob can't OOM
	// the panel through a misconfigured / hostile metadata URL.
	body := io.LimitReader(resp.Body, metadataMaxBytes+1)
	var ed saml.EntityDescriptor
	if err := xml.NewDecoder(body).Decode(&ed); err != nil {
		return nil, err
	}
	return &ed, nil
}

// SPMetadataXML returns the SP metadata XML that the IdP admin imports.
func (s *SAMLService) SPMetadataXML() ([]byte, error) {
	snap := s.snapshot()
	if snap == nil || snap.sp == nil {
		return nil, fmt.Errorf("saml not initialised")
	}
	return xml.MarshalIndent(snap.sp.Metadata(), "", "  ")
}

// buildAuthnURL returns the IdP redirect URL for an SP-initiated login, plus the
// AuthnRequest's ID so the caller can record which request a Response must
// answer.
//
// The relayState is supplied by the CALLER rather than being assembled here: the
// caller mints it (and already holds it) before the request exists, which is
// what lets the request record be written before the browser leaves the panel.
// sp is passed in rather than read from the service so the redirect and the
// record's configuration digest come from one snapshot.
func buildAuthnURL(sp *saml.ServiceProvider, relayState string) (redirectURL, requestID string, err error) {
	if sp == nil {
		return "", "", fmt.Errorf("saml not initialised")
	}
	idpURL := sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if idpURL == "" {
		return "", "", fmt.Errorf("idp metadata missing HTTP-Redirect binding")
	}
	req, err := sp.MakeAuthenticationRequest(idpURL, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", fmt.Errorf("make authn request: %w", err)
	}
	u, err := req.Redirect(relayState, sp)
	if err != nil {
		return "", "", fmt.Errorf("build redirect: %w", err)
	}
	// The whole redirect is returned as built: the SAMLRequest query is covered
	// by the IdP's expected signature, so re-assembling or re-encoding it here
	// would be a way to break the very thing it protects.
	return u.String(), req.ID, nil
}

// SAMLAssertion captures the subset of SAML attributes the user store cares about.
type SAMLAssertion struct {
	// Subject is the IdP-side immutable identifier — always the value of
	// <Subject><NameID>. The user store keys SSO accounts on this (not
	// UPN), so a UPN rename in the IdP doesn't reroute the assertion to a
	// different panel row. For deployments where the admin chose
	// `nameid` as the UPN source, Subject and UPN happen to be the
	// same string; otherwise Subject is the NameID (often a per-SP
	// pairwise hash for Entra, or the email/UPN for Okta/Google).
	Subject     string
	UPN         string
	Email       string
	DisplayName string
	Groups      []string
	// Attributes carries every <Attribute Name=...> in the assertion,
	// indexed by Name with the full value list. Lets the role-rule
	// matcher resolve a panel role from any IdP-emitted attribute (not
	// just groups) without the parser knowing about it ahead of time.
	Attributes map[string][]string
}

// samlStatusEnvelope is a minimal struct to extract the StatusCode and
// StatusMessage from a raw SAML Response without full validation.
type samlStatusEnvelope struct {
	XMLName xml.Name `xml:"Response"`
	Status  struct {
		StatusCode struct {
			Value      string `xml:"Value,attr"`
			StatusCode struct {
				Value string `xml:"Value,attr"`
			} `xml:"StatusCode"`
		} `xml:"StatusCode"`
		StatusMessage string `xml:"StatusMessage"`
	} `xml:"Status"`
}

// parseSAMLStatus decodes the raw base64 SAMLResponse and extracts the
// top-level and sub StatusCode values plus any StatusMessage. This is used
// only for enriching error messages when ParseResponse fails.
func parseSAMLStatus(rawB64 string) (topCode, subCode, message string) {
	// SAML base64 wraps at 76 chars; strip all whitespace before decoding.
	clean := strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t', ' ':
			return -1
		}
		return r
	}, rawB64)
	raw, err := base64.StdEncoding.DecodeString(clean)
	if err != nil {
		return "", "", ""
	}
	var env samlStatusEnvelope
	if err := xml.Unmarshal(raw, &env); err != nil {
		return "", "", ""
	}
	shortCode := func(urn string) string {
		if idx := strings.LastIndex(urn, ":"); idx >= 0 {
			return urn[idx+1:]
		}
		return urn
	}
	return shortCode(env.Status.StatusCode.Value),
		shortCode(env.Status.StatusCode.StatusCode.Value),
		strings.TrimSpace(env.Status.StatusMessage)
}

// precheckResponse enforces the structural and algorithm constraints on a raw
// SAML Response BEFORE the signature-verifying parser sees it: a required
// Destination, exactly one assertion, and SHA-256-or-stronger signature and
// digest algorithms (see internal/pkg/samlguard for why each is a gap in
// crewjam/saml rather than a redundant check).
//
// It decodes with base64.StdEncoding from the already-whitespace-stripped form
// value for the same reason crewjam does in parseResponseHTTP: the pre-check and
// the verification must judge the SAME bytes, or a difference in decoding would
// become a bypass. rawB64 is the PostForm value AFTER ParseACSResponse has
// stripped the MIME line wrapping some IdPs emit.
//
// A nil return means only "the verifier may proceed". The pre-check produces no
// identity data, and it deliberately runs before verification: the multi-
// assertion gap is exploitable precisely because a legitimate, correctly-signed
// assertion can be accompanied by a second one.
func precheckResponse(acsURL, rawB64 string) error {
	if rawB64 == "" {
		// Also the artifact-binding case: crewjam would divert to a SOAP
		// artifact resolution when SAMLart is present. PSP only ever builds
		// Redirect-binding AuthnRequests, so refusing an unrecognised payload
		// here is the fail-closed direction rather than a lost capability.
		return fmt.Errorf("%w: no SAMLResponse form value", samlguard.ErrMalformed)
	}
	decoded, err := base64.StdEncoding.DecodeString(rawB64)
	if err != nil {
		return fmt.Errorf("decode SAML response: %w", err)
	}
	return samlguard.New(acsURL).Check(decoded)
}

// errSAMLParsePanic marks a login refused because crewjam panicked while
// verifying the response.
var errSAMLParsePanic = errors.New("SAML response verification panicked")

// verifyResponse runs crewjam's verification and turns a panic into an error.
//
// GO-2026-6909 (crewjam/saml ≤ v0.5.1, fixed in v0.5.2) includes a nil
// dereference of an assertion's Subject AFTER the signature check. samlguard
// refuses that shape in a plaintext assertion, but it reads raw XML and cannot see
// inside an EncryptedAssertion, and validateAssertion makes the same unchecked
// assumption about other optional elements on EVERY path: a signed plaintext
// assertion without <Conditions>, or a SubjectConfirmation without
// SubjectConfirmationData, panics there too. So this covers all of them rather
// than one advisory's shapes. gin.Recovery would keep the process alive, but as a bare 500 that skips
// the refused-login handling and its auth event; recovering here makes it one
// more refused response. This is local to one parse and holds no lock, so
// nothing is left half-done by the unwind.
func verifyResponse(parse func() (*saml.Assertion, error)) (a *saml.Assertion, err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Warn("saml: response verification panicked", "panic", fmt.Sprint(p))
			a, err = nil, fmt.Errorf("%w: %v", errSAMLParsePanic, p)
		}
	}()
	return parse()
}

// ParseACSResponse validates the SAML Response posted by the IdP and
// returns the extracted attributes. possibleRequestIDs should contain the
// AuthnRequest ID stored at login time; pass nil only for IdP-initiated SSO.
//
// It is the protocol boundary, and the shape the replacement line's port takes.
// The production path is CompleteLogin, which takes the request context into
// account and calls parseACSResponse directly with the snapshot whose digest it
// already checked; a caller that has some other way of establishing the request
// context can use this entry point instead.
func (s *SAMLService) ParseACSResponse(r *http.Request, possibleRequestIDs []string) (*SAMLAssertion, error) {
	snap := s.snapshot()
	if snap == nil {
		return nil, fmt.Errorf("saml not initialised")
	}
	return s.parseACSResponse(snap.sp, snap.cfg, r, possibleRequestIDs)
}

// parseACSResponse does the work against an explicit runtime snapshot.
func (s *SAMLService) parseACSResponse(sp *saml.ServiceProvider, cfg *config.SAMLConfig, r *http.Request, possibleRequestIDs []string) (*SAMLAssertion, error) {
	if sp == nil {
		return nil, fmt.Errorf("saml not initialised")
	}
	if err := r.ParseForm(); err != nil {
		return nil, err
	}
	// crewjam/saml uses base64.StdEncoding which rejects newlines. Entra ID
	// (and some other IdPs) wrap the base64 payload at 76 chars (MIME style).
	// Strip whitespace in-place before handing the request to ParseResponse.
	if raw := r.PostForm.Get("SAMLResponse"); raw != "" {
		r.PostForm.Set("SAMLResponse", strings.Map(func(r rune) rune {
			switch r {
			case '\n', '\r', '\t', ' ':
				return -1
			}
			return r
		}, raw))
	}
	// Pre-check the response we are about to verify. It runs on the stripped
	// form value so it judges exactly the bytes crewjam decodes next, and it
	// refuses shapes crewjam would otherwise accept: an absent Destination, a
	// second assertion smuggled alongside a signed one, or a weak algorithm.
	if err := precheckResponse(cfg.SP.ACSURL, r.PostForm.Get("SAMLResponse")); err != nil {
		log.Warn("saml: response rejected by pre-check", "err", err)
		return nil, fmt.Errorf("SAML response rejected: %w", err)
	}
	assertion, err := verifyResponse(func() (*saml.Assertion, error) {
		return sp.ParseResponse(r, possibleRequestIDs)
	})
	if err != nil {
		// Log the private reason hidden inside InvalidResponseError.
		if ire, ok := err.(*saml.InvalidResponseError); ok {
			log.Warn("saml: parse response failed", "private_err", ire.PrivateErr)
		} else {
			log.Warn("saml: parse response failed", "err", err)
		}

		top, sub, msg := parseSAMLStatus(r.FormValue("SAMLResponse"))
		if top != "" && top != "Success" {
			detail := top
			if sub != "" {
				detail += "/" + sub
			}
			if msg != "" {
				detail += ": " + msg
			}
			return nil, fmt.Errorf("IdP rejected authentication (%s)", detail)
		}
		return nil, fmt.Errorf("parse SAML response: %w", err)
	}
	// Replay guard: refuse a SAMLResponse whose Assertion ID we have
	// already accepted within its NotOnOrAfter window. Done AFTER the
	// signature/NotOnOrAfter check so we only spend the map slot on
	// genuinely-valid assertions, never on attacker noise.
	// A SAML assertion MUST carry an ID (saml-core §2.3.3). Hard-reject an empty
	// one instead of skipping the replay check — otherwise an assertion with a
	// stripped/blank ID would bypass replay protection entirely.
	if assertion.ID == "" {
		return nil, fmt.Errorf("SAML assertion missing required ID")
	}
	now := s.now()
	if err := s.assertNotConsumed(r.Context(), assertion.ID, samlReplayExpiry(assertion, now), now); err != nil {
		if errors.Is(err, ErrSAMLAssertionReplayed) {
			log.Warn("saml: assertion replay detected", "assertion_id", assertion.ID)
		} else {
			// An unanswered replay question is an infrastructure fault, not an
			// attack. Logged at ERROR so a degraded control is visible instead of
			// being buried among ordinary SSO failures (ADR 0036 §6.5.1).
			log.Error("saml: replay store unavailable, refusing the login",
				"assertion_id", assertion.ID, "err", err)
		}
		return nil, fmt.Errorf("SAML response rejected: %w", err)
	}

	out := &SAMLAssertion{Attributes: map[string][]string{}}
	// Subject = NameID, always. This is the panel-side immutable
	// identity key used for SSO account lookup, independent of how
	// the admin chose to source the human-readable UPN below.
	if assertion.Subject != nil && assertion.Subject.NameID != nil {
		out.Subject = assertion.Subject.NameID.Value
	}
	// Subject identifier source is an admin policy decision. Two
	// supported values:
	//   * "nameid" (case-insensitive) — read from <Subject><NameID>.
	//     This is the SAML-spec-canonical location, default for Okta,
	//     Google Workspace, Keycloak, ADFS, OneLogin, etc.
	//   * any other value — treat as an Attribute Name URN and match
	//     it in <AttributeStatement>. Required for Microsoft Entra,
	//     whose default NameID is an opaque pairwise hash; admins on
	//     Entra add a UPN attribute claim and point this field at its
	//     URN.
	// Both paths are EXPLICIT — there is no implicit fallback from one
	// to the other. A misconfiguration fails the login with the exact
	// missing identifier in the error.
	upnFromNameID := strings.EqualFold(strings.TrimSpace(cfg.AttributeMapping.UPN), "nameid")
	if upnFromNameID {
		if assertion.Subject != nil && assertion.Subject.NameID != nil {
			out.UPN = assertion.Subject.NameID.Value
		}
	}
	for _, stmt := range assertion.AttributeStatements {
		for _, attr := range stmt.Attributes {
			for _, v := range attr.Values {
				// Record every attribute by its raw Name so role-rules
				// can match arbitrary IdP claims, not just the four
				// well-known fields below.
				if v.Value != "" {
					out.Attributes[attr.Name] = append(out.Attributes[attr.Name], v.Value)
				}
				switch attr.Name {
				case cfg.AttributeMapping.UPN:
					if !upnFromNameID && out.UPN == "" {
						out.UPN = v.Value
					}
				case cfg.AttributeMapping.Email:
					if out.Email == "" {
						out.Email = v.Value
					}
				case cfg.AttributeMapping.DisplayName:
					if out.DisplayName == "" {
						out.DisplayName = v.Value
					}
				case cfg.AttributeMapping.Groups:
					out.Groups = append(out.Groups, v.Value)
				}
			}
		}
	}
	if out.UPN == "" {
		if upnFromNameID {
			return nil, fmt.Errorf("SAML response missing <Subject><NameID> — the UPN source is configured as \"nameid\" but the IdP did not send one")
		}
		return nil, fmt.Errorf("SAML response missing UPN claim %q — add the matching attribute on the IdP side (or set the UPN source to \"nameid\" if your IdP carries it in <Subject><NameID>)", cfg.AttributeMapping.UPN)
	}

	// Per-login INFO: short audit-style line. Counts instead of full
	// group lists — names go in audit_log if admin needs them, no point
	// duplicating into stdout on every single SSO bounce.
	log.Info("saml: assertion parsed",
		"upn", out.UPN,
		"email", out.Email,
		"display_name", out.DisplayName,
		"groups_count", len(out.Groups),
		"role_rules", len(cfg.RoleRules),
	)
	// Self-diagnostic: if the admin asked for an attribute but the IdP
	// didn't deliver one, emit a one-time WARN with the full list of
	// Attribute Names the IdP actually sent. This is the "fix your
	// config" hint that all_attr_names used to provide — but only when
	// it's actually needed, not on every login.
	if out.DisplayName == "" && strings.TrimSpace(cfg.AttributeMapping.DisplayName) != "" {
		attrNames := make([]string, 0, len(out.Attributes))
		for k := range out.Attributes {
			attrNames = append(attrNames, k)
		}
		log.Warn("saml: display_name attribute not found in assertion",
			"configured_attr_name", cfg.AttributeMapping.DisplayName,
			"idp_sent_attr_names", attrNames,
		)
	}
	return out, nil
}
