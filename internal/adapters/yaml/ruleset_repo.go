package yaml

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
	"github.com/KazuhaHub/passwall-sub-panel/internal/ports"
)

// RuleSetRepo implements ports.RuleSetRepo. Each shared rule set is one YAML
// file under config/rulesets/.
//
// mtime cache: same rationale as TemplateRepo — /sub render walks every
// referenced ruleset, re-parsing YAML on each request was a measurable
// dominant cost at polling-fleet scale.
type RuleSetRepo struct {
	dir   string
	mu    sync.RWMutex
	cache sync.Map // map[string]ruleSetCacheEntry — key = absolute file path
	// slugIndex memoizes slug -> abs path for files whose filename doesn't match
	// their slug (notably the seeded default-rules.yaml with slug default_rules),
	// so /sub renders skip the full ReadDir scan. Self-healing: an entry is
	// re-verified against the (mtime-cached) file on read and dropped if stale,
	// so no explicit invalidation on Save/Delete is required.
	slugIndex sync.Map // map[string]string — key = slug, value = abs path
}

// ruleSetCacheEntry is keyed on (mtime, size), not mtime alone: saves rename a
// fresh file into place so mtime moves on any sane filesystem, but on a coarse
// timestamp filesystem two same-second edits would otherwise be invisible when
// they change the length. A same-mtime, same-length edit still escapes the
// cache; that only ever makes a read return the previous (self-consistent)
// content+revision, and cannot weaken SaveIfRevision, which hashes live bytes.
type ruleSetCacheEntry struct {
	mtime time.Time
	size  int64
	value *domain.RuleSet
}

// revisionOf is the rule set revision: first 16 hex chars of SHA-256 of the
// file bytes exactly as stored.
func revisionOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

func NewRuleSetRepo(configDir string) (*RuleSetRepo, error) {
	dir := filepath.Join(configDir, "rulesets")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &RuleSetRepo{dir: dir}, nil
}

type ruleSetFile struct {
	Slug                     string `yaml:"slug"`
	Name                     string `yaml:"name"`
	Sort                     int    `yaml:"sort"`
	Enabled                  bool   `yaml:"enabled"`
	DirectSubscriptionDomain bool   `yaml:"direct_subscription_domain,omitempty"`
	DirectNodeAddresses      bool   `yaml:"direct_node_addresses,omitempty"`
	// Official names the official release the rules are (see internal/seed).
	// Nothing here interprets it: it is read from the file and written back
	// unchanged, because a save rebuilds the file from the fields listed in
	// this struct and would otherwise drop it. Whether it still describes the
	// rules is decided where it is used, by comparing digests.
	Official          *yaml.Node                           `yaml:"official,omitempty"`
	ProxyGroupOrder   []string                             `yaml:"proxy_group_order"`
	ProxyGroupMembers map[string][]domain.ProxyGroupMember `yaml:"proxy_group_members,omitempty"`
	ProxyGroupOptions map[string]domain.ProxyGroupOptions  `yaml:"proxy_group_options,omitempty"`
	// MihomoRules reads the short-lived split main-rule format. New saves omit
	// it after merging the legacy stream into Content.
	MihomoRules            string                         `yaml:"mihomo_rules,omitempty"`
	MihomoSubRules         []domain.MihomoSubRule         `yaml:"mihomo_sub_rules,omitempty"`
	MihomoRematchOutbounds []domain.MihomoRematchOutbound `yaml:"mihomo_rematch_outbounds,omitempty"`
	Content                string                         `yaml:"content"`
}

func (r *RuleSetRepo) List(ctx context.Context) ([]*domain.RuleSet, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return nil, err
	}
	out := []*domain.RuleSet{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		rs, err := r.readFile(filepath.Join(r.dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", e.Name(), err)
		}
		out = append(out, rs)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].Slug < out[j].Slug
	})
	return out, nil
}

func (r *RuleSetRepo) ListPaged(ctx context.Context, p ports.Pagination) ([]*domain.RuleSet, int64, error) {
	all, err := r.List(ctx)
	if err != nil {
		return nil, 0, err
	}
	// Filter by keyword (slug / name).
	filtered := all[:0]
	for _, rs := range all {
		if keywordMatch(p.Keyword, rs.Slug, rs.Name) {
			filtered = append(filtered, rs)
		}
	}
	// Sort. Default "sort" mirrors the List() default ordering.
	switch p.SortBy {
	case "slug":
		sortBy(filtered, p.SortDir, func(a, b *domain.RuleSet) bool { return a.Slug < b.Slug })
	case "name":
		sortBy(filtered, p.SortDir, func(a, b *domain.RuleSet) bool { return a.Name < b.Name })
	default: // "sort" or unrecognized
		sortBy(filtered, p.SortDir, func(a, b *domain.RuleSet) bool {
			if a.Sort != b.Sort {
				return a.Sort < b.Sort
			}
			return a.Slug < b.Slug
		})
	}
	page, total := slicePage(filtered, p)
	return page, total, nil
}

func (r *RuleSetRepo) GetBySlug(ctx context.Context, slug string) (*domain.RuleSet, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, err := r.pathForSlug(slug)
	if err != nil {
		return nil, err
	}
	return r.readFile(p)
}

// Exclusive runs fn while no save, delete or read of this repository is in
// progress. It is for the one writer that does not go through Save: the
// official rules update rewrites a rule set file in place (internal/seed), and
// must not land between a save's revision check and its write.
func (r *RuleSetRepo) Exclusive(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn()
}

func (r *RuleSetRepo) Save(ctx context.Context, rs *domain.RuleSet) error {
	return r.save(rs, nil)
}

// SaveIfRevision implements the compare-and-write: read the live bytes, hash,
// compare, write — all under the write lock, so two writers holding the same
// base revision cannot both win. Deleted-on-disk is ErrNotFound (what
// GetBySlug returns), not a stale conflict.
func (r *RuleSetRepo) SaveIfRevision(ctx context.Context, rs *domain.RuleSet, baseRevision string) error {
	return r.save(rs, &baseRevision)
}

func (r *RuleSetRepo) save(rs *domain.RuleSet, base *string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if rs.Slug == "" {
		return fmt.Errorf("%w: rule set slug empty", domain.ErrValidation)
	}
	// Resolve the target file the SAME way GetBySlug/Delete do (pathForSlug):
	// an existing rule set with this slug is overwritten in place even when its
	// filename differs from the slug. The seeded default ships as
	// default-rules.yaml but carries slug "default_rules"; resolving by slug
	// alone (pathOf -> default_rules.yaml) wrote a SECOND file next to the seed,
	// so the list surfaced two rows sharing slug "default_rules". One slug now
	// maps to exactly one file. ErrNotFound = genuinely new slug -> create
	// <slug>.yaml via pathOf (but never when the caller asked for a
	// compare-and-write: there is nothing to compare against).
	p, err := r.pathForSlug(rs.Slug)
	if errors.Is(err, domain.ErrNotFound) && base == nil {
		p, err = r.pathOf(rs.Slug)
	}
	if err != nil {
		return err
	}
	if base != nil {
		live, err := os.ReadFile(p)
		if err != nil {
			if os.IsNotExist(err) {
				return domain.ErrNotFound
			}
			return err
		}
		if revisionOf(live) != *base {
			// Drop any cached copy so the caller's follow-up read of the
			// current document is fresh even if the edit evaded the cache key.
			r.cache.Delete(p)
			return domain.ErrStaleRevision
		}
	}
	doc := ruleSetFile{
		Slug:                     rs.Slug,
		Name:                     rs.Name,
		Sort:                     rs.Sort,
		Enabled:                  rs.Enabled,
		DirectSubscriptionDomain: rs.DirectSubscriptionDomain,
		DirectNodeAddresses:      rs.DirectNodeAddresses,
		Official:                 officialStampOf(p),
		ProxyGroupOrder:          rs.ProxyGroupOrder,
		ProxyGroupMembers:        rs.ProxyGroupMembers,
		ProxyGroupOptions:        rs.ProxyGroupOptions,
		MihomoSubRules:           rs.MihomoSubRules,
		MihomoRematchOutbounds:   rs.MihomoRematchOutbounds,
		Content:                  rs.Content,
	}
	written, err := writeYAMLBytes(p, doc)
	if err != nil {
		return err
	}
	r.cache.Delete(p)
	rs.Revision = revisionOf(written)
	return nil
}

func (r *RuleSetRepo) Delete(ctx context.Context, slug string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, err := r.pathForSlug(slug)
	if err != nil {
		return err
	}
	r.cache.Delete(p)
	return os.Remove(p)
}

func (r *RuleSetRepo) pathOf(slug string) (string, error) {
	return pathForSafeSlug(r.dir, slug, "rule set")
}

func (r *RuleSetRepo) pathForSlug(slug string) (string, error) {
	p, err := r.pathOf(slug)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(p); err == nil {
		return p, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}

	// Cached slug->path from a prior scan, re-verified against the (mtime-cached)
	// file so a vanished/renamed-slug entry self-heals via the scan below.
	if v, ok := r.slugIndex.Load(slug); ok {
		cached, _ := v.(string)
		if rs, err := r.readFile(cached); err == nil && rs.Slug == slug {
			return cached, nil
		}
		r.slugIndex.Delete(slug)
	}

	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		candidate := filepath.Join(r.dir, e.Name())
		rs, err := r.readFile(candidate)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", e.Name(), err)
		}
		if rs.Slug == slug {
			r.slugIndex.Store(slug, candidate)
			return candidate, nil
		}
	}
	return "", domain.ErrNotFound
}

func (r *RuleSetRepo) readFile(path string) (*domain.RuleSet, error) {
	st, statErr := os.Stat(path)
	if statErr == nil {
		if v, ok := r.cache.Load(path); ok {
			entry := v.(ruleSetCacheEntry)
			if entry.mtime.Equal(st.ModTime()) && entry.size == st.Size() {
				return entry.value, nil
			}
		}
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	rs, err := ParseRuleSet(b)
	if err != nil {
		return nil, err
	}
	if statErr == nil {
		r.cache.Store(path, ruleSetCacheEntry{mtime: st.ModTime(), size: st.Size(), value: rs})
	}
	return rs, nil
}

// ParseRuleSet reads a rule set file's bytes the way the repository does,
// members and options as stored. For a caller that holds a file's content
// before it is written (the official rules update checks the file it is about
// to write).
func ParseRuleSet(b []byte) (*domain.RuleSet, error) {
	var doc ruleSetFile
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	rs := &domain.RuleSet{
		Slug:                     doc.Slug,
		Name:                     doc.Name,
		Sort:                     doc.Sort,
		Enabled:                  doc.Enabled,
		DirectSubscriptionDomain: doc.DirectSubscriptionDomain,
		DirectNodeAddresses:      doc.DirectNodeAddresses,
		ProxyGroupOrder:          doc.ProxyGroupOrder,
		ProxyGroupMembers:        doc.ProxyGroupMembers,
		ProxyGroupOptions:        doc.ProxyGroupOptions,
		MihomoSubRules:           doc.MihomoSubRules,
		MihomoRematchOutbounds:   doc.MihomoRematchOutbounds,
		Content:                  mergeLegacyRuleSetContent(doc.MihomoRules, doc.Content),
		Revision:                 revisionOf(b),
	}
	return rs, nil
}

func mergeLegacyRuleSetContent(legacy, content string) string {
	legacy = strings.TrimRight(legacy, "\r\n")
	if legacy == "" {
		return content
	}
	content = strings.TrimLeft(content, "\r\n")
	if content == "" {
		return legacy
	}
	return legacy + "\n" + content
}

// officialStampOf returns the `official` block of the rule set file at path,
// or nil when the file is missing, unreadable or has none.
func officialStampOf(path string) *yaml.Node {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var doc struct {
		Official yaml.Node `yaml:"official"`
	}
	if yaml.Unmarshal(b, &doc) != nil || doc.Official.Kind != yaml.MappingNode {
		return nil
	}
	return &doc.Official
}
