package seed

import (
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpgradeManagedDefaultsUpdatesOnlyTheOfficialBundle(t *testing.T) {
	oldTemplate := []byte("old template\n")
	oldRules := []byte("old rules\n")
	olderRules := []byte("older rules\n")
	newTemplate := []byte("new template\n")
	newRules := []byte("new rules\n")
	updates := []managedDefaultUpdate{
		{relPath: "templates/default.yaml", oldSHA256s: []string{testSHA256(oldTemplate)}, newBody: newTemplate},
		{relPath: "rulesets/default.yaml", oldSHA256s: []string{testSHA256(olderRules), testSHA256(oldRules)}, newBody: newRules},
	}

	t.Run("both official defaults", func(t *testing.T) {
		dir := writeManagedTestFiles(t, oldTemplate, oldRules)
		if err := upgradeManagedDefaults(dir, updates); err != nil {
			t.Fatal(err)
		}
		assertManagedTestFile(t, dir, "templates/default.yaml", newTemplate)
		assertManagedTestFile(t, dir, "rulesets/default.yaml", newRules)
	})

	t.Run("earlier official defaults remain supported", func(t *testing.T) {
		dir := writeManagedTestFiles(t, oldTemplate, olderRules)
		if err := upgradeManagedDefaults(dir, updates); err != nil {
			t.Fatal(err)
		}
		assertManagedTestFile(t, dir, "templates/default.yaml", newTemplate)
		assertManagedTestFile(t, dir, "rulesets/default.yaml", newRules)
	})

	t.Run("one customized file preserves the whole bundle", func(t *testing.T) {
		dir := writeManagedTestFiles(t, []byte("administrator edit\n"), oldRules)
		if err := upgradeManagedDefaults(dir, updates); err != nil {
			t.Fatal(err)
		}
		assertManagedTestFile(t, dir, "templates/default.yaml", []byte("administrator edit\n"))
		assertManagedTestFile(t, dir, "rulesets/default.yaml", oldRules)
	})

	t.Run("interrupted update completes", func(t *testing.T) {
		dir := writeManagedTestFiles(t, newTemplate, oldRules)
		if err := upgradeManagedDefaults(dir, updates); err != nil {
			t.Fatal(err)
		}
		assertManagedTestFile(t, dir, "templates/default.yaml", newTemplate)
		assertManagedTestFile(t, dir, "rulesets/default.yaml", newRules)
	})
}

func TestRoutingDefaultMigrationSourcesExistAndChanged(t *testing.T) {
	checks := map[string][]string{
		"templates/default-mihomo.yaml": {
			"13cd9b7b8d29447f86fd46503536e15359e07116c302d3b5364a66e879a84c3c",
		},
		"rulesets/default-rules.yaml": {
			"01c4be93d1bb183336940faa8ed8ebf0f08110adee12327405ab659be282adbc",
			"81ca6e2e15c700478b8a15b59ef006f4f2b46043b587484b6b6238b7dee039c3",
			"caf6d32b70f2ae4a66b5879e409280caa3552a1121a8bc137164e1c32efa112d",
			"1eab50bef8b214380cceaabacf89d1a4ec5b223193b853a53466274fac73fbe2",
			"e97534ef1ca29916168f330ce70e422ceeecdd2c43b0be5aa76766d8608cd830",
			"14692e1ae32d2fd4a084b3ef11c71c917fd28477cf82773444f6c9fefa71edd9",
			"b7b10358378847a2f3d5e7f37d0a4d1d43fa9724e07a659b7646afec10859342",
			"40c71bc63a564edd7b6c9ca816c573d1dad03d4b43f9f79d1441aaeee5482aaa",
		},
	}
	for relPath, oldHashes := range checks {
		body, err := defaultsFS.ReadFile("files/" + relPath)
		if err != nil {
			t.Fatalf("read %s: %v", relPath, err)
		}
		for _, oldHash := range oldHashes {
			if testSHA256(body) == oldHash {
				t.Fatalf("managed default %s still equals its legacy hash", relPath)
			}
		}
	}
}

func TestEnsureUpgradesPreviousIndependentRoutingDefaults(t *testing.T) {
	template, err := defaultsFS.ReadFile("files/templates/default-mihomo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	rules, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	currentRules := rules
	rules = rulesBeforeClaudeCoverage(t, rulesBeforeCleanup(t))
	rules = []byte(strings.ReplaceAll(string(rules), "\r\n", "\n"))
	// The REJECT-QUIC / PASS-UDP defaults were replaced by DIRECT UDP with QUIC
	// following it. Only the explanatory comments differ in the file; the
	// selector members themselves come from the renderer.
	previousRejectQUICRules := []byte(strings.NewReplacer(
		"  # HTTP/3's usual transport (UDP/443) has its own runtime selector. It defaults\n"+
			"  # to the general 🎮 UDP控制 selector, so one switch governs all UDP; a\n"+
			"  # subscriber can still select the proxy, DIRECT, or REJECT (which lets\n"+
			"  # browsers fall back to TCP) for QUIC alone.\n",
		"  # HTTP/3's usual transport (UDP/443) has its own runtime selector. It defaults\n"+
			"  # to REJECT so browsers immediately fall back to TCP instead of stalling on\n"+
			"  # a slow UDP path; a subscriber can independently select the proxy or DIRECT.\n",
		"  # All remaining non-local UDP -> the 🎮 UDP控制 selector, default DIRECT.\n"+
			"  # DIRECT allows UDP without relying on the proxy node's UDP support; it\n"+
			"  # leaves from the local exit IP, which can differ from the TCP proxy exit.\n"+
			"  # PASS (Mihomo only) hands UDP to the service rules below instead.\n",
		"  # All remaining non-local UDP -> the 🎮 UDP控制 selector, default PASS.\n"+
			"  # PASS continues through the later domain/region rules, so each service keeps\n"+
			"  # its normal routing decision instead of all UDP being forced direct or proxy.\n",
	).Replace(string(rules)))
	if got := testSHA256(previousRejectQUICRules); got != "e97534ef1ca29916168f330ce70e422ceeecdd2c43b0be5aa76766d8608cd830" {
		t.Fatalf("previous reject-QUIC rules hash = %s", got)
	}
	previousBeta10Rules := []byte(strings.NewReplacer(
		"  # HTTP/3's usual transport (UDP/443) has its own runtime selector. It defaults\n"+
			"  # to REJECT so browsers immediately fall back to TCP instead of stalling on\n"+
			"  # a slow UDP path; a subscriber can independently select the proxy or DIRECT.\n",
		"  # HTTP/3's usual transport (UDP/443) has its own runtime selector. It defaults\n"+
			"  # to DIRECT so a slow UDP-capable proxy does not stall normal web browsing;\n"+
			"  # a subscriber can independently select the proxy or REJECT (which lets\n"+
			"  # browsers fall back to TCP).\n",
	).Replace(string(previousRejectQUICRules)))
	if got := testSHA256(previousBeta10Rules); got != "1eab50bef8b214380cceaabacf89d1a4ec5b223193b853a53466274fac73fbe2" {
		t.Fatalf("previous beta.10 rules hash = %s", got)
	}
	// Reconstruct prior official prefixes without copying the unchanged
	// 9,000-line tail. Their pinned hashes prove they are published defaults.
	previousDirectRules := []byte(strings.NewReplacer(
		"  # HTTP/3's usual transport (UDP/443) has its own runtime selector. It defaults\n"+
			"  # to DIRECT so a slow UDP-capable proxy does not stall normal web browsing;\n"+
			"  # a subscriber can independently select the proxy or REJECT (which lets\n"+
			"  # browsers fall back to TCP).\n",
		"  # HTTP/3's usual transport (UDP/443) has its own runtime selector. It defaults\n"+
			"  # to the general UDP selector (DIRECT), but a subscriber can independently force the\n"+
			"  # selected proxy, DIRECT, or REJECT (which lets browsers fall back to TCP).\n",
		"  # All remaining non-local UDP -> the 🎮 UDP控制 selector, default PASS.\n"+
			"  # PASS continues through the later domain/region rules, so each service keeps\n"+
			"  # its normal routing decision instead of all UDP being forced direct or proxy.\n",
		"  # All remaining non-local UDP -> the 🎮 UDP控制 selector, default DIRECT.\n"+
			"  # UDP stays enabled and uses the local exit IP even when the main node is a proxy.\n",
	).Replace(string(previousBeta10Rules)))
	if got := testSHA256(previousDirectRules); got != "caf6d32b70f2ae4a66b5879e409280caa3552a1121a8bc137164e1c32efa112d" {
		t.Fatalf("previous direct-default rules hash = %s", got)
	}
	previousBeta7Rules := []byte(strings.NewReplacer(
		"  - '🎮 UDP控制'\n  - '⚡ QUIC控制'\n", "  - '⚡ QUIC控制'\n  - '🎮 UDP控制'\n",
		"to the general UDP selector (DIRECT), but", "to the general UDP selector, but",
		"  # All remaining non-local UDP -> the 🎮 UDP控制 selector, default DIRECT.\n"+
			"  # UDP stays enabled and uses the local exit IP even when the main node is a proxy.\n"+
			"  # Group display order is UDP then QUIC; matching must remain QUIC then UDP.\n"+
			"  # Both rules\n",
		"  # All remaining non-local UDP -> the 🎮 UDP控制 selector. Both rules\n",
	).Replace(string(previousDirectRules)))
	if got := testSHA256(previousBeta7Rules); got != "81ca6e2e15c700478b8a15b59ef006f4f2b46043b587484b6b6238b7dee039c3" {
		t.Fatalf("previous beta.7 rules hash = %s", got)
	}
	for _, tc := range []struct {
		name              string
		sourceRules       []byte
		customizeTemplate bool
		customizeRules    bool
	}{
		{name: "untouched reject-QUIC defaults upgrade", sourceRules: previousRejectQUICRules},
		{name: "untouched beta.10 defaults upgrade", sourceRules: previousBeta10Rules},
		{name: "untouched direct defaults upgrade", sourceRules: previousDirectRules},
		{name: "untouched beta.7 defaults upgrade", sourceRules: previousBeta7Rules},
		{name: "customized template preserves whole bundle", sourceRules: previousRejectQUICRules, customizeTemplate: true},
		{name: "customized rules preserve whole bundle", sourceRules: previousRejectQUICRules, customizeRules: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			oldTemplate := append([]byte(nil), template...)
			oldRules := append([]byte(nil), tc.sourceRules...)
			if tc.customizeTemplate {
				oldTemplate = append(oldTemplate, []byte("# administrator customization\n")...)
			}
			if tc.customizeRules {
				oldRules = append(oldRules, []byte("# administrator customization\n")...)
			}
			for relPath, body := range map[string][]byte{
				"templates/default-mihomo.yaml": oldTemplate,
				"rulesets/default-rules.yaml":   oldRules,
			} {
				path := filepath.Join(dir, relPath)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, body, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			wantTemplate := template
			wantRules := currentRules
			if tc.customizeTemplate || tc.customizeRules {
				wantTemplate = oldTemplate
				wantRules = oldRules
			}
			// Ensure must be idempotent for both upgraded and customized bundles.
			for attempt := 0; attempt < 2; attempt++ {
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				assertManagedTestFile(t, dir, "templates/default-mihomo.yaml", wantTemplate)
				assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", wantRules)
			}
		})
	}
}

// stunRulesBlock is the comment and rules that send WebRTC STUN/TURN to the
// 📡 STUN控制 selector, inserted right before the general UDP comment.
const stunRulesBlock = "  # WebRTC STUN/TURN gets its own 📡 STUN控制 selector, default 🚀 节点选择, so\n" +
	"  # a browser's STUN probe reports the proxy exit instead of the local IP while\n" +
	"  # all other UDP keeps the location-neutral local exit below. 3478 and 5349 are\n" +
	"  # the standard STUN/TURN ports (RFC 8489, RFC 8656); 19302-19309 is Google's\n" +
	"  # published Meet media range, which its public STUN servers use. Port 3478\n" +
	"  # also carries domestic TURN, console NAT checks and Tailscale discovery, so\n" +
	"  # subscribers can switch the selector to follow 🎮 UDP控制, DIRECT or REJECT.\n" +
	"  # Matched by port only: STUN/TURN on other ports (e.g. TURN over 443) is not\n" +
	"  # covered, and an intranet TURN reached by hostname goes through this\n" +
	"  # selector too. One port or range per rule, because sing-box cannot express\n" +
	"  # Mihomo's \"a/b\" port lists.\n" +
	"  - AND,((NETWORK,UDP),(DST-PORT,3478)),📡 STUN控制\n" +
	"  - AND,((NETWORK,UDP),(DST-PORT,5349)),📡 STUN控制\n" +
	"  - AND,((NETWORK,UDP),(DST-PORT,19302-19309)),📡 STUN控制\n"

// stunGroupOrderLine is the proxy_group_order entry added with the block.
const stunGroupOrderLine = "  - '📡 STUN控制'\n"

// rulesBeforeCleanup returns the official rules as shipped before dead rules
// were pruned. Every older official version is rebuilt from it, since the
// pruning removed about 1,500 lines that string replacements cannot restore.
func rulesBeforeCleanup(t *testing.T) []byte {
	t.Helper()
	f, err := os.Open("testdata/default-rules-before-cleanup.yaml.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if got := testSHA256(body); got != rulesBeforeCleanupSHA256 {
		t.Fatalf("pre-cleanup fixture hash = %s", got)
	}
	return body
}

const rulesBeforeCleanupSHA256 = "b7b10358378847a2f3d5e7f37d0a4d1d43fa9724e07a659b7646afec10859342"

// rulesBeforeSTUNRules returns the official rules as shipped before the STUN
// rules were added. Only that block differs.
func rulesBeforeSTUNRules(t *testing.T, body []byte) []byte {
	t.Helper()
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	if strings.Count(text, stunRulesBlock) != 1 || strings.Count(text, stunGroupOrderLine) != 1 {
		t.Fatal("STUN rules block or group order entry is missing")
	}
	text = strings.Replace(text, stunGroupOrderLine, "", 1)
	return []byte(strings.Replace(text, stunRulesBlock, "", 1))
}

func rulesBeforeClaudeCoverage(t *testing.T, body []byte) []byte {
	t.Helper()
	text := string(rulesBeforeSTUNRules(t, body))
	start := strings.Index(text, "  # Claude keeps the AI exit")
	end := strings.Index(text, "  # All remaining non-local UDP")
	if start < 0 || end <= start {
		t.Fatal("Claude routing block is missing or misplaced")
	}
	previous := text[:start] + text[end:]
	previous = strings.Replace(previous,
		"  # to REJECT so browsers fall back to TCP; subscribers can still select DIRECT,\n"+
			"  # the proxy, or the general UDP selector to allow QUIC explicitly.\n",
		"  # to the general 🎮 UDP控制 selector, so one switch governs all UDP; a\n"+
			"  # subscriber can still select the proxy, DIRECT, or REJECT (which lets\n"+
			"  # browsers fall back to TCP) for QUIC alone.\n", 1)
	return []byte(previous)
}

func TestEnsureUpgradesClaudeRulesWithoutOverwritingCustomization(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeClaudeCoverage(t, rulesBeforeCleanup(t))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "c01ee0f606137c543324517816117c30c9f3c5f5815073c10af81d81592dee8b"},
		{"CRLF", previousCRLF, "ebb8aab2ef90c66ecfc3e63fd7bec1a9cde62482c012465aab015211df32349d"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				// The rules upgrade must work even when both client templates are customized.
				for _, name := range []string{"default-mihomo.yaml", "default-sing-box.yaml"} {
					path := filepath.Join(dir, "templates", name)
					if err := os.WriteFile(path, []byte("# customized template\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
					for _, name := range []string{"default-mihomo.yaml", "default-sing-box.yaml"} {
						assertManagedTestFile(t, dir, "templates/"+name, []byte("# customized template\n"))
					}
				}
			})
		}
	}
}

func TestEnsureUpgradesUnmodifiedDNSDefaults(t *testing.T) {
	const oldHost = "v5brh3pn84.cloudflare-gateway.com"
	const newHost = "l9f26nnn5d.cloudflare-gateway.com"
	const previousMihomoForeign = `      # Foreign domains -> org Cloudflare Gateway (primary; bare resolution
      # verified working — TCP ping + full DoH Status:0), public Cloudflare
      # 1.1.1.1 / 1.0.0.1 as backup. The CF IPs carry IP SANs so DoH-by-IP
      # validates cleanly; Google 8.8.8.8-by-IP is NOT used (its cert is
      # dns.google-only, no IP SAN -> would fail certificate validation).
      "geosite:geolocation-!cn":
      - https://l9f26nnn5d.cloudflare-gateway.com/dns-query
      - https://1.1.1.1/dns-query
      - https://1.0.0.1/dns-query`
	files := []struct {
		relPath     string
		oldLFHash   string
		oldCRLFHash string
	}{
		{"templates/default-mihomo.yaml", "f7e3a2784a67fcdf38ba580f51ba0ae577aac4bcfc1c72efc32c8c39ca4f3e4b", "426353853592fb9a17afe5cbe801c8c674fc9394ad052b45b3b6ea20789b093d"},
		{"templates/default-sing-box.yaml", "e73031f8844a9bc54922510ff209286f3fb24f709de448427fb32f0ebef5cf27", "6cfb82005a288b1b2a662cb91dd249337f0678b3ff0df4a10551b25f735439f8"},
	}
	for _, tc := range []struct {
		name                    string
		customized              string
		crlf                    bool
		previousGatewayHostOnly bool
	}{
		{"LF both untouched", "", false, false},
		{"CRLF both untouched", "", true, false},
		{"Gateway hostname only", "", false, true},
		{"customized Mihomo", files[0].relPath, false, false},
		{"customized Sing-box", files[1].relPath, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			wants := make(map[string][]byte)
			for _, file := range files {
				current, err := defaultsFS.ReadFile("files/" + file.relPath)
				if err != nil {
					t.Fatal(err)
				}
				previousText := strings.ReplaceAll(string(current), "\r\n", "\n")
				if file.relPath == files[0].relPath {
					previousText = string(templateBeforeDNSTransportDirect(t, []byte(previousText)))
				}
				oldHash := file.oldLFHash
				if file.relPath == files[0].relPath {
					start := strings.Index(previousText, "      # Foreign domains ->")
					if start < 0 {
						t.Fatal("missing Mihomo foreign DNS policy")
					}
					end := strings.Index(previousText[start:], "\n\n  proxies:")
					if end < 0 {
						t.Fatal("missing Mihomo proxies block after DNS policy")
					}
					previousText = previousText[:start] + previousMihomoForeign + previousText[start+end:]
					if tc.previousGatewayHostOnly {
						oldHash = "fbe93907df14dcfe5a6d26207c7fbd5b717be1734491bbeb5aa6de66d636af47"
					}
				}
				if !tc.previousGatewayHostOnly || file.relPath != files[0].relPath {
					previousText = strings.Replace(previousText, newHost, oldHost, 1)
				}
				previous := []byte(previousText)
				if tc.crlf {
					previous = []byte(strings.ReplaceAll(string(previous), "\n", "\r\n"))
					if tc.previousGatewayHostOnly && file.relPath == files[0].relPath {
						oldHash = "802667bf6c7caf954dc431bbd926b045583333a570320172a082621a6a635038"
					} else {
						oldHash = file.oldCRLFHash
					}
				}
				if got := testSHA256(previous); got != oldHash {
					t.Fatalf("previous %s hash = %s", file.relPath, got)
				}
				want := current
				if file.relPath == tc.customized {
					previous = append(previous, []byte("# administrator customization\n")...)
					want = previous
				}
				wants[file.relPath] = want
				path := filepath.Join(dir, file.relPath)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, previous, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for attempt := 0; attempt < 2; attempt++ {
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				for relPath, want := range wants {
					assertManagedTestFile(t, dir, relPath, want)
				}
			}
		})
	}
}

func writeManagedTestFiles(t *testing.T, template, rules []byte) string {
	t.Helper()
	dir := t.TempDir()
	for relPath, body := range map[string][]byte{
		"templates/default.yaml": template,
		"rulesets/default.yaml":  rules,
	} {
		path := filepath.Join(dir, relPath)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func assertManagedTestFile(t *testing.T, dir, relPath string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, relPath))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s = %q, want %q", relPath, got, want)
	}
}

func testSHA256(body []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func TestEnsureUpgradesRulesToSTUNControl(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeSTUNRules(t, rulesBeforeCleanup(t))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "14692e1ae32d2fd4a084b3ef11c71c917fd28477cf82773444f6c9fefa71edd9"},
		{"CRLF", previousCRLF, "a7f0ea1a5a5016a88a7621f1bd774d240a2be64c2249e0ecb932028b23dcd5c5"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				// Customized client templates must not hold the rules upgrade back.
				for _, name := range []string{"default-mihomo.yaml", "default-sing-box.yaml"} {
					if err := os.WriteFile(filepath.Join(dir, "templates", name), []byte("# customized template\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

func TestEnsureUpgradesRulesToPrunedRuleSet(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeCleanup(t)
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, rulesBeforeCleanupSHA256},
		{"CRLF", previousCRLF, "e92932191783b19cd09d6af477b834a8c2b268fa6e9de202f3235a5fc0e5faba"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"default-mihomo.yaml", "default-sing-box.yaml"} {
					if err := os.WriteFile(filepath.Join(dir, "templates", name), []byte("# customized template\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

const directNodeAddressesLine = "direct_node_addresses: true\n"

// rulesBeforeDirectNodeAddresses returns the official rules as shipped before
// the shipped rule set turned on DIRECT node addresses.
func rulesBeforeDirectNodeAddresses(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	if strings.Count(body, directNodeAddressesLine) != 1 {
		t.Fatalf("shipped rules carry %d %q lines", strings.Count(body, directNodeAddressesLine), directNodeAddressesLine)
	}
	return []byte(strings.Replace(body, directNodeAddressesLine, "", 1))
}

func TestEnsureUpgradesRulesToDirectNodeAddresses(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeDirectNodeAddresses(t, rulesBeforeTencentGroup(t, rulesBeforeApplePush(t, rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t))))))))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "40c71bc63a564edd7b6c9ca816c573d1dad03d4b43f9f79d1441aaeee5482aaa"},
		{"CRLF", previousCRLF, "2a57b96716a13d926cd81b2a5e7dd6bdb9606a53bca38daf1966d840aa731fa5"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"default-mihomo.yaml", "default-sing-box.yaml"} {
					if err := os.WriteFile(filepath.Join(dir, "templates", name), []byte("# customized template\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// tencentGroupOrderLine and tencentRulesBlock are what the 🐧 腾讯 change added
// to the shipped rules: one proxy_group_order entry and one commented block of
// rules ahead of the first 📢 谷歌FCM rule.
const tencentGroupOrderLine = "  - '🐧 腾讯'\n"

// rulesBeforeTencentGroup returns the official rules as shipped before the
// 🐧 腾讯 group: the order entry and every line from the block's first comment
// through its last rule are removed, and vv.video.qq.com goes back to its
// former place among the 🌏 国内媒体 rules.
func rulesBeforeTencentGroup(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	if strings.Count(body, tencentGroupOrderLine) != 1 {
		t.Fatalf("shipped rules carry %d %q lines", strings.Count(body, tencentGroupOrderLine), tencentGroupOrderLine)
	}
	body = strings.Replace(body, tencentGroupOrderLine, "", 1)
	const first = "  # Tencent goes to 🐧 腾讯"
	const last = "  - IP-ASN,139341,🐧 腾讯,no-resolve\n"
	start := strings.Index(body, first)
	end := strings.Index(body, last)
	if start < 0 || end < start {
		t.Fatalf("Tencent block not found: start=%d end=%d", start, end)
	}
	body = body[:start] + body[end+len(last):]
	// The block also moved vv.video.qq.com up from among the 🌏 国内媒体 rules.
	const vv = "  - DOMAIN-SUFFIX,vv.video.qq.com,🌏 国内媒体\n"
	const before = "  - DOMAIN-SUFFIX,v.smtcdns.com,🌏 国内媒体\n"
	if strings.Count(body, before) != 1 || strings.Contains(body, vv) {
		t.Fatalf("cannot restore vv.video.qq.com to its former place")
	}
	return []byte(strings.Replace(body, before, before+vv, 1))
}

func TestEnsureUpgradesRulesToTencentGroup(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeTencentGroup(t, rulesBeforeApplePush(t, rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t)))))))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "7f3b73bb21ae61a1beae3563bd6b5a37c77f3f2535d46685f6d894f289e10136"},
		{"CRLF", previousCRLF, "9f70fd7f5ed1969ce8017a7f1a56990b9c9a2c7b7f088810b9e9430f38197777"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// dnsTransportBlockStart and dnsTransportBlockEnd bound what the DNS-transport
// change added to the shipped Mihomo template: one commented block of DIRECT
// rules at the very top of `rules:`.
const (
	dnsTransportBlockStart = "    # Resolver transport stays DIRECT"
	dnsTransportBlockEnd   = "    - IP-CIDR6,2a06:98c1:54::/48,DIRECT,no-resolve\n"
)

// templateBeforeDNSTransportDirect returns the official Mihomo template as
// shipped before the DNS-transport block: every line from the block's first
// comment through its last rule is removed.
func templateBeforeDNSTransportDirect(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	start := strings.Index(body, dnsTransportBlockStart)
	end := strings.Index(body, dnsTransportBlockEnd)
	if start < 0 || end < start || strings.Count(body, dnsTransportBlockStart) != 1 {
		t.Fatalf("DNS transport block not found: start=%d end=%d", start, end)
	}
	return []byte(body[:start] + body[end+len(dnsTransportBlockEnd):])
}

func TestEnsureUpgradesMihomoTemplateToDNSTransportDirect(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/templates/default-mihomo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := templateBeforeDNSTransportDirect(t, current)
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "08859558f96483afad643fd9d0816a1cf9cffad24a7a342db16f8b4aebcf0938"},
		{"CRLF", previousCRLF, "9b0c84df4231a56eb9664e6dd8e28d564519825cc5efbb9ecfbd8c275bc549a2"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s template hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("# administrator customization\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "templates/default-mihomo.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "templates/default-mihomo.yaml", want)
				}
			})
		}
	}
}

// applePushOrderLine is the proxy_group_order entry the 📢 苹果推送 change added.
const applePushOrderLine = "  - '📢 苹果推送'\n"

// rulesBeforeApplePush returns the official rules as shipped before the
// 📢 苹果推送 group: the order entry and the commented APNs block, from its
// first comment line through its last rule, are removed.
func rulesBeforeApplePush(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	if strings.Count(body, applePushOrderLine) != 1 {
		t.Fatalf("shipped rules carry %d %q lines", strings.Count(body, applePushOrderLine), applePushOrderLine)
	}
	body = strings.Replace(body, applePushOrderLine, "", 1)
	const first = "  # APNs goes to 📢 苹果推送"
	const last = "  - IP-CIDR6,2a01:b740:a42::/48,📢 苹果推送,no-resolve\n"
	start := strings.Index(body, first)
	end := strings.Index(body, last)
	if start < 0 || end < start {
		t.Fatalf("APNs block not found: start=%d end=%d", start, end)
	}
	return []byte(body[:start] + body[end+len(last):])
}

func TestEnsureUpgradesRulesToApplePushGroup(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeApplePush(t, rulesBeforeTencentCIDRs(t, rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t)))))))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "0eb94e7bd5590e65d9f7378cd6c89a7a640e37d793bb8432bdd8c20d1c89bbc7"},
		{"CRLF", previousCRLF, "d7372cfaccada6ec4a9f29ed013fb2bd3d80f69eb0f38d4d2c551a9a52ce768b"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// rulesBeforeTencentCIDRs returns the official rules as shipped before the
// 🐧 腾讯 IP-CIDR lines: the three rules are removed and the comment that
// explains them goes back to the single sing-box remark it replaced.
func rulesBeforeTencentCIDRs(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	cut := func(first, last, with string) {
		t.Helper()
		start := strings.Index(body, first)
		end := strings.Index(body, last)
		if start < 0 || end < start {
			t.Fatalf("Tencent CIDR text %q not found: start=%d end=%d", first, start, end)
		}
		body = body[:start] + with + body[end+len(last):]
	}
	cut("  # The CIDR lines repeat", "so the ASN lines stay.\n",
		"  # sing-box has no IP-ASN rule, so there only the GEOSITE line applies.\n")
	cut("  - IP-CIDR,43.128.0.0/10,", "  - IP-CIDR,161.120.0.0/16,🐧 腾讯,no-resolve\n", "")
	return []byte(body)
}

func TestEnsureUpgradesRulesToTencentCIDRs(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeTencentCIDRs(t, rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t))))))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "339f22f1fefaac26988874e6a002bf461cb7b0ed948e15424769de89040a1dc8"},
		{"CRLF", previousCRLF, "ac641d0159912a1d640da593fc45d4b4754c8f151dfb266608f35c5ca7084493"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// rulesBeforeGoogleProxy returns the official rules as shipped while the Google
// names with servers in mainland China were still 🎯 全球直连: the two proxy lines
// (no comment sits above them, as a comment would split the rule group in the
// editor) are removed and each DIRECT line goes back where it was.
func rulesBeforeGoogleProxy(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	const first, last = "  - DOMAIN-SUFFIX,app-measurement.com,🚀 节点选择\n", "  - DOMAIN-SUFFIX,clickserve.dartsearch.net,🚀 节点选择\n"
	start, end := strings.Index(body, first), strings.Index(body, last)
	if start < 0 || end < start {
		t.Fatalf("Google proxy lines not found: start=%d end=%d", start, end)
	}
	body = body[:start] + body[end+len(last):]
	insert := func(before string, rules ...string) {
		t.Helper()
		at := "  - " + before + ",🎯 全球直连\n"
		if strings.Count(body, at) != 1 {
			t.Fatalf("anchor %q found %d times", before, strings.Count(body, at))
		}
		body = strings.Replace(body, at, "  - "+strings.Join(rules, ",🎯 全球直连\n  - ")+",🎯 全球直连\n"+at, 1)
	}
	insert("DOMAIN-SUFFIX,tracking-protection.cdn.mozilla.net", "DOMAIN,dl.google.com", "DOMAIN-SUFFIX,googletraveladservices.com")
	insert("DOMAIN-SUFFIX,googletagmanager.com", "DOMAIN-SUFFIX,app-measurement.com", "DOMAIN-SUFFIX,cache.pack.google.com",
		"DOMAIN-SUFFIX,clickserve.dartsearch.net", "DOMAIN-SUFFIX,crl.pki.goog", "DOMAIN-SUFFIX,dl.google.com", "DOMAIN-SUFFIX,dl.l.google.com")
	insert("DOMAIN-SUFFIX,recaptcha.net", "DOMAIN-SUFFIX,ocsp.pki.goog")
	insert("DOMAIN-SUFFIX,settings.crashlytics.com", "DOMAIN-SUFFIX,safebrowsing-cache.google.com")
	insert("DOMAIN-SUFFIX,www-googletagmanager.l.google.com", "DOMAIN-SUFFIX,ssl-google-analytics.l.google.com",
		"DOMAIN-SUFFIX,toolbarqueries.google.com", "DOMAIN-SUFFIX,tools.google.com", "DOMAIN-SUFFIX,tools.l.google.com")
	return []byte(body)
}

func TestEnsureUpgradesRulesToGoogleProxy(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t)))))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "a4aae1569b774524c33962be750a442e0617560b9ef2eea87dbf48795b6a49e2"},
		{"CRLF", previousCRLF, "ac6ba59b0de418a977565fd872a2f21721a469e8bdd2b5909f81ce301fb181b8"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// huluGroupOrderLine is the proxy_group_order entry the 🎬 葫芦视频 Hulu change added.
const huluGroupOrderLine = "  - '🎬 葫芦视频 Hulu'\n"

// rulesBeforeHuluGroup returns the official rules as shipped before the
// 🎬 葫芦视频 Hulu group: the order entry and the comment above the Hulu rules
// are removed, and those rules go back to 🌍 国外媒体.
func rulesBeforeHuluGroup(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	if strings.Count(body, huluGroupOrderLine) != 1 {
		t.Fatalf("shipped rules carry %d %q lines", strings.Count(body, huluGroupOrderLine), huluGroupOrderLine)
	}
	body = strings.Replace(body, huluGroupOrderLine, "", 1)
	start := strings.Index(body, "  # Hulu goes to 🎬 葫芦视频 Hulu")
	end := strings.Index(body, "  - DOMAIN-SUFFIX,cws-hulu.conviva.com,")
	if start < 0 || end < start {
		t.Fatalf("Hulu comment not found: start=%d end=%d", start, end)
	}
	body = body[:start] + body[end:]
	if got := strings.Count(body, ",🎬 葫芦视频 Hulu\n"); got != 7 {
		t.Fatalf("shipped rules send %d rules to 🎬 葫芦视频 Hulu, want 7", got)
	}
	return []byte(strings.ReplaceAll(body, ",🎬 葫芦视频 Hulu\n", ",🌍 国外媒体\n"))
}

func TestEnsureUpgradesRulesToHuluGroup(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t))))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "a7be306f47b4f1f0325cfa36fb1e490b2ca21e1aab920463e0cb6cfb62483e2c"},
		{"CRLF", previousCRLF, "f3d2655ab401fcb7dd91587febef272eb8b7d6504efadce8b4736ae92a18a2d6"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// aiGroupMovedLines is how the shipped proxy_group_order lists 💬 Ai平台 since it
// moved up to sit right under 🚀 节点选择.
const aiGroupMovedLines = "  - '🚀 节点选择'\n" +
	"  # Right under the main selector: of the service groups it is the one\n" +
	"  # most often pinned to an exit of its own.\n" +
	"  - '💬 Ai平台'\n"

// rulesBeforeAIGroupMoved returns the official rules as shipped while
// 💬 Ai平台 was still listed first among the groups that default to 🚀 节点选择,
// after the UDP, QUIC and STUN controls.
func rulesBeforeAIGroupMoved(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	const defaultsHeading = "  # Default: 🚀 节点选择\n"
	if strings.Count(body, aiGroupMovedLines) != 1 || strings.Count(body, defaultsHeading) != 1 {
		t.Fatalf("shipped rules do not list 💬 Ai平台 right after 🚀 节点选择")
	}
	body = strings.Replace(body, aiGroupMovedLines, "  - '🚀 节点选择'\n", 1)
	return []byte(strings.Replace(body, defaultsHeading, defaultsHeading+"  - '💬 Ai平台'\n", 1))
}

func TestEnsureUpgradesRulesToAIGroupOrder(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeAIGroupMoved(t, rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t)))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "960fa682f168d13a1bf8fa8e6b7386b2a6b1ca40588731622bfea7361dabc32d"},
		{"CRLF", previousCRLF, "55c9a4e262a583537579b3deb05f971615339493aa814b2e7bd4c78f430d6f5e"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		for _, customized := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/customized_rules=%t", source.name, customized), func(t *testing.T) {
				dir := t.TempDir()
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				previous := append([]byte(nil), source.body...)
				want := current
				if customized {
					previous = append(previous, []byte("  # customized rules\n")...)
					want = previous
				}
				if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), previous, 0o644); err != nil {
					t.Fatal(err)
				}
				for attempt := 0; attempt < 2; attempt++ {
					if err := Ensure(dir); err != nil {
						t.Fatal(err)
					}
					assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", want)
				}
			})
		}
	}
}

// rulesBeforeOfficialStamp returns the official rules as shipped before they
// named their own release: the `official` block and the comment above it are
// removed.
func rulesBeforeOfficialStamp(t *testing.T, current []byte) []byte {
	t.Helper()
	body := string(current)
	start := strings.Index(body, "# Which official release these rules are.")
	end := strings.Index(body, "proxy_group_order:\n")
	if start < 0 || end < start || !strings.Contains(body[start:end], "\nofficial:\n") {
		t.Fatalf("official stamp not found: start=%d end=%d", start, end)
	}
	return []byte(body[:start] + body[end:])
}

func TestEnsureUpgradesRulesToOfficialStamp(t *testing.T) {
	current, err := defaultsFS.ReadFile("files/rulesets/default-rules.yaml")
	if err != nil {
		t.Fatal(err)
	}
	previousLF := rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t))
	previousCRLF := []byte(strings.ReplaceAll(string(previousLF), "\n", "\r\n"))
	for _, source := range []struct {
		name string
		body []byte
		hash string
	}{
		{"LF", previousLF, "92a3ac29dd5a9891d7ac04b69ce815cec2a3aaf467e22c54ae2218e96cb88f77"},
		{"CRLF", previousCRLF, "16ed864aa13b4a6aaf7f779a476f459132988cdc7ef3d0d2d67b183478d3b4cc"},
	} {
		if got := testSHA256(source.body); got != source.hash {
			t.Fatalf("previous official %s rules hash = %s, want %s", source.name, got, source.hash)
		}
		t.Run(source.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Ensure(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "rulesets/default-rules.yaml"), source.body, 0o644); err != nil {
				t.Fatal(err)
			}
			for attempt := 0; attempt < 2; attempt++ {
				if err := Ensure(dir); err != nil {
					t.Fatal(err)
				}
				// Byte-identical to the embedded file: comments and layout stay.
				assertManagedTestFile(t, dir, "rulesets/default-rules.yaml", current)
			}
		})
	}
}

// lastRulesMaintainedHere returns the last official rules that were maintained
// in this repository, serial 0. The rules have come from the rules repository
// since, so the releases the whole-file upgrade chain knows are rebuilt from
// this copy rather than from the embedded file.
func lastRulesMaintainedHere(t *testing.T) []byte {
	t.Helper()
	body, err := os.ReadFile("testdata/default-rules-serial-0.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return body
}
