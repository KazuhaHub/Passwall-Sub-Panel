// Package seed releases default rulesets and templates into the runtime
// config directory on first launch. The defaults are embedded into the
// binary, so the panel can boot from an empty config dir whether it lives
// on a freshly bind-mounted Docker volume or a clean systemd /opt/psp path.
//
// Existing files in the config dir are never overwritten unless every file in
// a versioned migration bundle is byte-for-byte identical to a known official
// default. This lets untouched installations receive correctness fixes while
// preserving any administrator customization.
package seed

import (
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"gopkg.in/yaml.v3"
)

// The "all:" prefix includes dotfiles, so hidden default fragments (if any
// are added later) are still picked up.
//
//go:embed all:files
var defaultsFS embed.FS

// RestoreBySlug walks the embedded files under files/<subdir>/, finds
// the YAML whose `slug:` field matches the requested slug, and writes
// its contents back to <configDir>/<subdir>/<embed-basename>. The
// embed basename is used (not "<slug>.yaml") because seed file names
// and slug fields don't have to match — default-rules.yaml carries
// slug: default_rules — and we want to overwrite the same file the
// yaml repo's pathForSlug already discovers.
//
// Used by the admin "reset to default" affordance for templates and
// rulesets. Returns ErrSeedNotFound when no embedded YAML in that
// subdir carries the requested slug so callers can map it to a 404.
func RestoreBySlug(configDir, subdir, slug string) error {
	body, basename, err := findEmbedBySlug(subdir, slug)
	if err != nil {
		return err
	}
	targetDir := filepath.Join(configDir, subdir)
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", targetDir, err)
	}
	target := filepath.Join(targetDir, basename)
	if err := os.WriteFile(target, body, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", target, err)
	}
	return nil
}

// HasSeededSlug reports whether the binary carries an embedded YAML in
// files/<subdir>/ whose slug: field matches the requested slug. Used by
// admin write paths (Delete) to refuse mutations that would orphan a
// canonical default — the Reset button only works as a recovery when
// the slug still exists.
func HasSeededSlug(subdir, slug string) bool {
	_, _, err := findEmbedBySlug(subdir, slug)
	return err == nil
}

// findEmbedBySlug returns (file body, file basename) for the entry in
// files/<subdir>/ whose YAML `slug:` matches. ErrSeedNotFound when no
// match is found.
func findEmbedBySlug(subdir, slug string) ([]byte, string, error) {
	entries, err := defaultsFS.ReadDir("files/" + subdir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, "", ErrSeedNotFound
		}
		return nil, "", fmt.Errorf("read embed dir files/%s: %w", subdir, err)
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".yaml" {
			continue
		}
		embedPath := "files/" + subdir + "/" + e.Name()
		body, err := defaultsFS.ReadFile(embedPath)
		if err != nil {
			return nil, "", fmt.Errorf("read embed %s: %w", embedPath, err)
		}
		var head struct {
			Slug string `yaml:"slug"`
		}
		if err := yaml.Unmarshal(body, &head); err != nil {
			continue
		}
		if head.Slug == slug {
			return body, e.Name(), nil
		}
	}
	return nil, "", ErrSeedNotFound
}

// ErrSeedNotFound is returned by Restore when relPath isn't carried in
// the binary. Sentinel so HTTP handlers can map it to 404.
var ErrSeedNotFound = errors.New("seed: no embedded default for this slug")

// Ensure walks the baked-in defaults and writes any file that is missing
// under configDir. Existing files are preserved except for explicit,
// hash-gated migrations of byte-identical former official defaults.
func Ensure(configDir string) error {
	if err := fs.WalkDir(defaultsFS, "files", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if path == "files" {
			return nil
		}
		rel := path[len("files/"):]
		target := filepath.Join(configDir, rel)

		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}

		if _, err := os.Stat(target); err == nil {
			return nil // already present — preserve admin edits
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("stat %s: %w", target, err)
		}

		body, err := defaultsFS.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read embed %s: %w", path, err)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return fmt.Errorf("mkdir %s: %w", filepath.Dir(target), err)
		}
		if err := os.WriteFile(target, body, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", target, err)
		}
		return nil
	}); err != nil {
		return err
	}
	if err := upgradeUnmodifiedRoutingDefaults(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedDNSDefaults(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedClaudeDefaults(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedSTUNDefaults(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedPrunedRules(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedDirectNodeAddresses(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedTencentGroup(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedApplePushGroup(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedTencentCIDRs(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedGoogleProxy(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedHuluGroup(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedAIGroupOrder(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedOfficialStamp(configDir); err != nil {
		return err
	}
	if err := upgradeUnmodifiedDNSTransportDirect(configDir); err != nil {
		return err
	}
	// Last, and from here on the only way the rule set is upgraded: by its
	// rules rather than by its file, so a rule set whose settings were changed
	// in the panel still follows the official rules. See official_rules.go.
	return upgradeOfficialRules(configDir)
}

// upgradeUnmodifiedOfficialStamp adds the `official` stamp to an untouched
// official ruleset, keeping the file byte-identical to the embedded one. It is
// the last whole-file step for the rule set: this chain is frozen, and later
// releases reach an installation through upgradeOfficialRules, which needs no
// entry per release.
func upgradeUnmodifiedOfficialStamp(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with 💬 Ai平台 moved up, before the stamp.
			"92a3ac29dd5a9891d7ac04b69ce815cec2a3aaf467e22c54ae2218e96cb88f77",
			"16ed864aa13b4a6aaf7f779a476f459132988cdc7ef3d0d2d67b183478d3b4cc",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedDNSTransportDirect adds the "Resolver transport stays
// DIRECT" block (Cloudflare Gateway's DoT anycast, 172.64.36.0/24 and
// 2a06:98c1:54::/48 — deliberately not a port-853 rule) at the top of an
// untouched official Mihomo template. A router running Mihomo whose own
// resolver forwards DoT to the Gateway otherwise has that traffic fall to the
// final group and follow the node selector, so a node switch (or outage)
// moves or breaks the whole LAN's name resolution. Only the
// template changes. Earlier template steps already write the embedded current
// body, so an older official template reaches this block in one boot.
func upgradeUnmodifiedDNSTransportDirect(configDir string) error {
	const relPath = "templates/default-mihomo.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF templates before the DNS transport block.
			"08859558f96483afad643fd9d0816a1cf9cffad24a7a342db16f8b4aebcf0938",
			"9b0c84df4231a56eb9664e6dd8e28d564519825cc5efbb9ecfbd8c275bc549a2",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedAIGroupOrder moves 💬 Ai平台 up to sit right under
// 🚀 节点选择 in the proxy_group_order of an untouched official ruleset. Of the
// service groups it is the one most often pinned to an exit of its own, so it
// is listed where a subscriber finds it first. Only the display order changes:
// no rule, member or default moves.
func upgradeUnmodifiedAIGroupOrder(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with 🎬 葫芦视频 Hulu, before 💬 Ai平台 moved up.
			"960fa682f168d13a1bf8fa8e6b7386b2a6b1ca40588731622bfea7361dabc32d",
			"55c9a4e262a583537579b3deb05f971615339493aa814b2e7bd4c78f430d6f5e",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedHuluGroup adds the 🎬 葫芦视频 Hulu selector (default
// 🚀 节点选择) and moves the Hulu (United States) domains to it from 🌍 国外媒体 in
// an untouched official ruleset. Hulu checks the region on every playback
// request, so an administrator needs to pin it to a US exit apart from other
// foreign media. Hulu no longer follows a choice made in 🌍 国外媒体: where that
// group was left on its default nothing changes, otherwise Hulu goes back to
// 🚀 节点选择 until it is pinned in its own group.
// hulu.jp is a separate service and stays where it was.
func upgradeUnmodifiedHuluGroup(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with the Google names proxied, before 🎬 葫芦视频 Hulu.
			"a7be306f47b4f1f0325cfa36fb1e490b2ca21e1aab920463e0cb6cfb62483e2c",
			"f3d2655ab401fcb7dd91587febef272eb8b7d6504efadce8b4736ae92a18a2d6",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedGoogleProxy moves the Google names that have servers in
// mainland China (dl.google.com, crl.pki.goog, ...) from 🎯 全球直连 to the proxy
// in an untouched official ruleset. The template resolves them abroad, so from
// mainland China the direct connection went to a foreign address and timed out.
// Most of them then match DOMAIN-KEYWORD google or DOMAIN-SUFFIX pki.goog; the
// two that match neither get proxy rules of their own.
func upgradeUnmodifiedGoogleProxy(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with the Tencent CIDRs and these names DIRECT.
			"a4aae1569b774524c33962be750a442e0617560b9ef2eea87dbf48795b6a49e2",
			"ac6ba59b0de418a977565fd872a2f21721a469e8bdd2b5909f81ce301fb181b8",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedTencentCIDRs adds the 🐧 腾讯 IP-CIDR rules to an untouched
// official ruleset. Clash Mi ignores IP-ASN on iOS and sing-box has no such
// rule, so there a WeChat connection made straight to an overseas Tencent IP
// still fell through to 🐟 漏网之鱼 and the proxy.
func upgradeUnmodifiedTencentCIDRs(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with 📢 苹果推送, before the Tencent CIDRs.
			"339f22f1fefaac26988874e6a002bf461cb7b0ed948e15424769de89040a1dc8",
			"ac641d0159912a1d640da593fc45d4b4754c8f151dfb266608f35c5ca7084493",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedApplePushGroup adds the 📢 苹果推送 selector (default
// 🚀 节点选择) and the push.apple.com / APNs CIDR rules to an untouched official
// ruleset. An iPhone's long-lived APNs connection otherwise matches the
// apple.com rule, goes DIRECT through 🍎 苹果服务 and, from mainland China,
// delays or loses every app's notifications. The rules sit ahead of the
// apple.com and 17.0.0.0/8 rules and name only Apple's published APNs ranges,
// so no other Apple traffic changes path.
func upgradeUnmodifiedApplePushGroup(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with 🐧 腾讯, before 📢 苹果推送.
			"0eb94e7bd5590e65d9f7378cd6c89a7a640e37d793bb8432bdd8c20d1c89bbc7",
			"d7372cfaccada6ec4a9f29ed013fb2bd3d80f69eb0f38d4d2c551a9a52ce768b",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedTencentGroup adds the 🐧 腾讯 selector (default DIRECT) and
// its GEOSITE/IP-ASN rules to an untouched official ruleset. Connections made
// straight to a Tencent IP outside GEOIP CN, such as the Singapore servers
// WeChat accounts registered abroad use, otherwise fall through to 🐟 漏网之鱼
// and the proxy. The rules sit after the ad-blocking and app-cleanup rules, so
// no rejected host changes.
func upgradeUnmodifiedTencentGroup(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with direct_node_addresses, before 🐧 腾讯.
			"7f3b73bb21ae61a1beae3563bd6b5a37c77f3f2535d46685f6d894f289e10136",
			"9f70fd7f5ed1969ce8017a7f1a56990b9c9a2c7b7f088810b9e9430f38197777",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedDirectNodeAddresses turns on DIRECT rules for the user's
// node addresses in an untouched official ruleset. They keep a second proxy
// layer in front of the client (a router running the same subscription) from
// sending the client's connection to its node through another node.
func upgradeUnmodifiedDirectNodeAddresses(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF pruned rules, before direct_node_addresses.
			"40c71bc63a564edd7b6c9ca816c573d1dad03d4b43f9f79d1441aaeee5482aaa",
			"2a57b96716a13d926cd81b2a5e7dd6bdb9606a53bca38daf1966d840aa731fa5",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedPrunedRules replaces an untouched official ruleset that
// still carries about 1,500 rules no connection could reach (repeats, and
// rules covered by an earlier suffix or keyword) with the pruned one. Routing
// changes only for the hosts whose covered rule was the intended one (kazuha.us
// direct, Copilot and Azure AI hosts, three Netflix hosts REJECTed, two more to
// the Netflix group) and for the added AI services. The moved rules sit after
// the QUIC/STUN/UDP rules, so UDP policy is unchanged.
func upgradeUnmodifiedPrunedRules(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules with the STUN selector, before pruning.
			"b7b10358378847a2f3d5e7f37d0a4d1d43fa9724e07a659b7646afec10859342",
			"e92932191783b19cd09d6af477b834a8c2b268fa6e9de202f3235a5fc0e5faba",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedSTUNDefaults adds the rules that send WebRTC STUN/TURN
// ports to the 📡 STUN控制 selector (default 🚀 节点选择) ahead of general UDP, which otherwise leaves
// from the local exit and lets a STUN probe report the subscriber's real IP.
// Like the Claude upgrade it touches the ruleset alone, so customized client
// templates do not hold it back.
func upgradeUnmodifiedSTUNDefaults(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules before the STUN rules.
			"14692e1ae32d2fd4a084b3ef11c71c917fd28477cf82773444f6c9fefa71edd9",
			"a7f0ea1a5a5016a88a7621f1bd774d240a2be64c2249e0ecb932028b23dcd5c5",
		},
		newBody: body,
	}})
}

type managedDefaultUpdate struct {
	relPath    string
	oldSHA256s []string
	newBody    []byte
}

// upgradeUnmodifiedClaudeDefaults adds Claude domains and inbound IP ranges
// after the global QUIC policy and ahead of general UDP. Only the shared ruleset
// changes, so a customized client template does not prevent an untouched
// ruleset from receiving the fix.
func upgradeUnmodifiedClaudeDefaults(configDir string) error {
	const relPath = "rulesets/default-rules.yaml"
	body, err := defaultsFS.ReadFile("files/" + relPath)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", relPath, err)
	}
	return upgradeManagedDefaults(configDir, []managedDefaultUpdate{{
		relPath: relPath,
		oldSHA256s: []string{
			// Official LF and CRLF rules before Claude short-link/IP coverage.
			"c01ee0f606137c543324517816117c30c9f3c5f5815073c10af81d81592dee8b",
			"ebb8aab2ef90c66ecfc3e63fd7bec1a9cde62482c012465aab015211df32349d",
		},
		newBody: body,
	}})
}

// upgradeUnmodifiedRoutingDefaults upgrades known official routing defaults to
// the current independent QUIC/UDP selectors. The two files form one bundle: if either
// contains administrator edits, neither is changed, avoiding a half-upgraded
// routing policy. A file already at the new embedded version is also accepted,
// so an interrupted two-file update completes on the next boot.
func upgradeUnmodifiedRoutingDefaults(configDir string) error {
	updates := []managedDefaultUpdate{
		{relPath: "templates/default-mihomo.yaml", oldSHA256s: []string{
			"13cd9b7b8d29447f86fd46503536e15359e07116c302d3b5364a66e879a84c3c",
			// Official template before the resolver-transport DIRECT block, so a
			// template at that version beside an old routing rule set still
			// converges in one boot.
			"08859558f96483afad643fd9d0816a1cf9cffad24a7a342db16f8b4aebcf0938",
		}},
		{relPath: "rulesets/default-rules.yaml", oldSHA256s: []string{
			"01c4be93d1bb183336940faa8ed8ebf0f08110adee12327405ab659be282adbc",
			// Independent selectors with QUIC displayed before UDP, through v4.0.0-beta.7.
			"81ca6e2e15c700478b8a15b59ef006f4f2b46043b587484b6b6238b7dee039c3",
			// UDP then QUIC display order, with both selectors defaulting DIRECT.
			"caf6d32b70f2ae4a66b5879e409280caa3552a1121a8bc137164e1c32efa112d",
			// UDP defaults PASS and QUIC defaults DIRECT, through v4.0.0-beta.10.
			"1eab50bef8b214380cceaabacf89d1a4ec5b223193b853a53466274fac73fbe2",
			// UDP defaults PASS and QUIC defaults REJECT, until UDP returned to DIRECT
			// with QUIC following it.
			"e97534ef1ca29916168f330ce70e422ceeecdd2c43b0be5aa76766d8608cd830",
			// Claude coverage, before the STUN rules. Listed so an untouched
			// pre-routing template beside it upgrades in the same boot instead of
			// waiting for the STUN upgrade to rewrite the rules first.
			"14692e1ae32d2fd4a084b3ef11c71c917fd28477cf82773444f6c9fefa71edd9",
			// STUN selector, before the dead rules were pruned; same reason.
			"b7b10358378847a2f3d5e7f37d0a4d1d43fa9724e07a659b7646afec10859342",
			// Pruned rules, before direct_node_addresses; same reason.
			"40c71bc63a564edd7b6c9ca816c573d1dad03d4b43f9f79d1441aaeee5482aaa",
			// direct_node_addresses, before the 🐧 腾讯 group; same reason.
			"7f3b73bb21ae61a1beae3563bd6b5a37c77f3f2535d46685f6d894f289e10136",
			// 🐧 腾讯, before the 📢 苹果推送 group; same reason.
			"0eb94e7bd5590e65d9f7378cd6c89a7a640e37d793bb8432bdd8c20d1c89bbc7",
			// 📢 苹果推送, before the Tencent CIDRs; same reason.
			"339f22f1fefaac26988874e6a002bf461cb7b0ed948e15424769de89040a1dc8",
			// Tencent CIDRs, before the Google names left DIRECT; same reason.
			"a4aae1569b774524c33962be750a442e0617560b9ef2eea87dbf48795b6a49e2",
			// Google names proxied, before the 🎬 葫芦视频 Hulu group; same reason.
			"a7be306f47b4f1f0325cfa36fb1e490b2ca21e1aab920463e0cb6cfb62483e2c",
			// 🎬 葫芦视频 Hulu, before 💬 Ai平台 moved up; same reason.
			"960fa682f168d13a1bf8fa8e6b7386b2a6b1ca40588731622bfea7361dabc32d",
			// 💬 Ai平台 moved up, before the official stamp; same reason.
			"92a3ac29dd5a9891d7ac04b69ce815cec2a3aaf467e22c54ae2218e96cb88f77",
			// The official stamp, serial 0: the last rules maintained in this
			// repository, before they came from the rules repository; same reason.
			// Closed here: later rules are recognised by their content, and the
			// template beside them catches up one start later at worst.
			"91f2337bdefc77d800e42473f71d3afc6f9b085ab9f220f4d95b2c41381e18d4",
		}},
	}
	for i := range updates {
		body, err := defaultsFS.ReadFile("files/" + updates[i].relPath)
		if err != nil {
			return fmt.Errorf("read managed default files/%s: %w", updates[i].relPath, err)
		}
		updates[i].newBody = body
	}
	return upgradeManagedDefaults(configDir, updates)
}

// upgradeUnmodifiedDNSDefaults updates each untouched template independently,
// so administrator edits to one template do not hold back the other.
func upgradeUnmodifiedDNSDefaults(configDir string) error {
	for _, update := range []managedDefaultUpdate{
		{relPath: "templates/default-mihomo.yaml", oldSHA256s: []string{
			// Official LF and CRLF checkouts of the previous default.
			"f7e3a2784a67fcdf38ba580f51ba0ae577aac4bcfc1c72efc32c8c39ca4f3e4b",
			"426353853592fb9a17afe5cbe801c8c674fc9394ad052b45b3b6ea20789b093d",
			// The Gateway hostname update before selector-aware DNS routing.
			"fbe93907df14dcfe5a6d26207c7fbd5b717be1734491bbeb5aa6de66d636af47",
			"802667bf6c7caf954dc431bbd926b045583333a570320172a082621a6a635038",
		}},
		{relPath: "templates/default-sing-box.yaml", oldSHA256s: []string{
			"e73031f8844a9bc54922510ff209286f3fb24f709de448427fb32f0ebef5cf27",
			"6cfb82005a288b1b2a662cb91dd249337f0678b3ff0df4a10551b25f735439f8",
		}},
	} {
		body, err := defaultsFS.ReadFile("files/" + update.relPath)
		if err != nil {
			return fmt.Errorf("read managed default files/%s: %w", update.relPath, err)
		}
		update.newBody = body
		if err := upgradeManagedDefaults(configDir, []managedDefaultUpdate{update}); err != nil {
			return err
		}
	}
	return nil
}

func upgradeManagedDefaults(configDir string, updates []managedDefaultUpdate) error {
	needsWrite := make([]bool, len(updates))
	for i, update := range updates {
		body, err := os.ReadFile(filepath.Join(configDir, update.relPath))
		if err != nil {
			return fmt.Errorf("read managed default %s: %w", update.relPath, err)
		}
		currentHash := fmt.Sprintf("%x", sha256.Sum256(body))
		newHash := fmt.Sprintf("%x", sha256.Sum256(update.newBody))
		switch {
		case currentHash == newHash:
			// Already upgraded (or newly created by Ensure).
		case slices.Contains(update.oldSHA256s, currentHash):
			needsWrite[i] = true
		default:
			return nil // bundle contains an administrator customization
		}
	}
	for i, update := range updates {
		if !needsWrite[i] {
			continue
		}
		target := filepath.Join(configDir, update.relPath)
		if err := os.WriteFile(target, update.newBody, 0o644); err != nil {
			return fmt.Errorf("upgrade managed default %s: %w", update.relPath, err)
		}
	}
	return nil
}
