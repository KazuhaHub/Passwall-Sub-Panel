package seed

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const officialRulesRelPath = "rulesets/default-rules.yaml"

type officialRulesDoc struct {
	Slug                     string              `yaml:"slug"`
	Name                     string              `yaml:"name"`
	Sort                     int                 `yaml:"sort"`
	Enabled                  bool                `yaml:"enabled"`
	DirectSubscriptionDomain bool                `yaml:"direct_subscription_domain,omitempty"`
	DirectNodeAddresses      bool                `yaml:"direct_node_addresses,omitempty"`
	Official                 *officialRulesStamp `yaml:"official,omitempty"`
	ProxyGroupOrder          []string            `yaml:"proxy_group_order"`
	ProxyGroupMembers        map[string]any      `yaml:"proxy_group_members,omitempty"`
	ProxyGroupOptions        map[string]any      `yaml:"proxy_group_options,omitempty"`
	Content                  string              `yaml:"content"`
}

func embeddedOfficialRules(t *testing.T) []byte {
	t.Helper()
	body, err := defaultsFS.ReadFile("files/" + officialRulesRelPath)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func parseOfficialRules(t *testing.T, body []byte) officialRulesDoc {
	t.Helper()
	var doc officialRulesDoc
	if err := yaml.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

// resaved writes the document the way a save from the panel does: every field
// re-serialised, comments gone, so the file's own digest matches nothing.
func resaved(t *testing.T, doc officialRulesDoc) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// newerOfficialRules is a release after the embedded one: one rule and one
// group more, under the next serial.
func newerOfficialRules(t *testing.T) ([]byte, officialRulesDoc) {
	t.Helper()
	doc := parseOfficialRules(t, embeddedOfficialRules(t))
	const group = "🧪 新增分组 Added"
	at := slices.Index(doc.ProxyGroupOrder, "🎥 奈飞视频")
	if at < 0 {
		t.Fatal("embedded order has no 🎥 奈飞视频")
	}
	doc.ProxyGroupOrder = slices.Insert(slices.Clone(doc.ProxyGroupOrder), at+1, group)
	doc.Content = "- DOMAIN-SUFFIX,added.example," + group + "\n" + doc.Content
	doc.Official = &officialRulesStamp{
		Serial:        doc.Official.Serial + 7,
		ContentSHA256: officialContentSHA256(doc.Content),
		OrderSHA256:   officialOrderSHA256(doc.ProxyGroupOrder),
	}
	return resaved(t, doc), doc
}

func writeOfficialRules(t *testing.T, body []byte) string {
	t.Helper()
	dir := t.TempDir()
	if err := Ensure(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, officialRulesRelPath), body, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readOfficialRules(t *testing.T, dir string) ([]byte, officialRulesDoc) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, officialRulesRelPath))
	if err != nil {
		t.Fatal(err)
	}
	return body, parseOfficialRules(t, body)
}

// The embedded rule set states which release it is. Everything below compares
// against that statement, so it has to describe the file it sits in.
func TestEmbeddedOfficialRulesCarryATrueStamp(t *testing.T) {
	doc := parseOfficialRules(t, embeddedOfficialRules(t))
	if doc.Official == nil {
		t.Fatal("embedded rules carry no official stamp")
	}
	if got := officialContentSHA256(doc.Content); doc.Official.ContentSHA256 != got {
		t.Errorf("content_sha256 = %s, the rules hash to %s", doc.Official.ContentSHA256, got)
	}
	if got := officialOrderSHA256(doc.ProxyGroupOrder); doc.Official.OrderSHA256 != got {
		t.Errorf("order_sha256 = %s, the order hashes to %s", doc.Official.OrderSHA256, got)
	}
}

// A line-ending change must not make official rules look edited.
func TestOfficialContentDigestIgnoresLineEndings(t *testing.T) {
	if officialContentSHA256("- a\r\n- b\r\n") != officialContentSHA256("- a\n- b\n") {
		t.Fatal("CRLF and LF rules hash differently")
	}
}

// An installation whose administrator changed members, options or a switch in
// the panel has untouched rules in a re-serialised file. It takes the new rules
// and keeps everything it set.
func TestOfficialRulesUpgradeKeepsLocalSettings(t *testing.T) {
	newer, want := newerOfficialRules(t)
	// The last rules from before stamps, as saved by a version that did not
	// know the stamp: recognised by the closed list of historical digests.
	local := parseOfficialRules(t, lastRulesMaintainedHere(t))
	local.Official = nil
	local.DirectSubscriptionDomain = true
	local.ProxyGroupMembers = map[string]any{"💬 Ai平台": []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
	local.ProxyGroupOptions = map[string]any{"💬 Ai平台": map[string]any{"type": "url-test"}}
	dir := writeOfficialRules(t, resaved(t, local))

	for attempt := 0; attempt < 2; attempt++ {
		if err := upgradeOfficialRulesTo(dir, newer); err != nil {
			t.Fatal(err)
		}
		_, got := readOfficialRules(t, dir)
		if got.Content != want.Content {
			t.Fatalf("attempt %d: rules were not replaced", attempt)
		}
		if got.Official == nil || *got.Official != *want.Official {
			t.Fatalf("attempt %d: stamp = %+v, want %+v", attempt, got.Official, want.Official)
		}
		if !slices.Equal(got.ProxyGroupOrder, want.ProxyGroupOrder) {
			t.Fatalf("attempt %d: an untouched official order must become the new one, got %v", attempt, got.ProxyGroupOrder)
		}
		if !got.DirectSubscriptionDomain || !got.DirectNodeAddresses || got.Slug != "default_rules" || !got.Enabled {
			t.Fatalf("attempt %d: local switches lost: %+v", attempt, got)
		}
		if len(got.ProxyGroupMembers) != 1 || len(got.ProxyGroupOptions) != 1 {
			t.Fatalf("attempt %d: members or options lost", attempt)
		}
	}
}

// A reordered list stays as the administrator arranged it; a group the new
// release adds goes after the group it follows in the official order.
func TestOfficialRulesUpgradeMergesIntoACustomOrder(t *testing.T) {
	newer, want := newerOfficialRules(t)
	local := parseOfficialRules(t, embeddedOfficialRules(t))
	order := slices.Clone(local.ProxyGroupOrder)
	slices.Reverse(order)
	local.ProxyGroupOrder = order
	dir := writeOfficialRules(t, resaved(t, local))

	if err := upgradeOfficialRulesTo(dir, newer); err != nil {
		t.Fatal(err)
	}
	_, got := readOfficialRules(t, dir)
	if got.Content != want.Content {
		t.Fatal("rules were not replaced")
	}
	wantOrder := slices.Clone(order)
	wantOrder = slices.Insert(wantOrder, slices.Index(wantOrder, "🎥 奈飞视频")+1, "🧪 新增分组 Added")
	if !slices.Equal(got.ProxyGroupOrder, wantOrder) {
		t.Fatalf("order = %v, want %v", got.ProxyGroupOrder, wantOrder)
	}
}

// Rules an administrator edited are theirs: nothing is replaced.
func TestOfficialRulesUpgradeLeavesEditedRulesAlone(t *testing.T) {
	newer, _ := newerOfficialRules(t)
	for name, edit := range map[string]func(*officialRulesDoc){
		"rule added, no stamp": func(d *officialRulesDoc) {
			d.Official = nil
			d.Content = "- DOMAIN,mine.example,DIRECT\n" + d.Content
		},
		"rule added under a stale stamp": func(d *officialRulesDoc) {
			d.Content = "- DOMAIN,mine.example,DIRECT\n" + d.Content
		},
	} {
		t.Run(name, func(t *testing.T) {
			local := parseOfficialRules(t, embeddedOfficialRules(t))
			edit(&local)
			before := resaved(t, local)
			dir := writeOfficialRules(t, before)
			if err := upgradeOfficialRulesTo(dir, newer); err != nil {
				t.Fatal(err)
			}
			if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, before) {
				t.Fatal("a rule set with edited rules was rewritten")
			}
		})
	}
}

// A later release reached the installation another way (a newer build that was
// rolled back): the older embedded rules must not replace it.
func TestOfficialRulesUpgradeNeverGoesBackwards(t *testing.T) {
	newer, _ := newerOfficialRules(t)
	dir := writeOfficialRules(t, newer)
	if err := upgradeOfficialRulesTo(dir, embeddedOfficialRules(t)); err != nil {
		t.Fatal(err)
	}
	if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, newer) {
		t.Fatal("newer official rules were replaced by older ones")
	}
}

// Rules recognised only by their stamp (a release this build has never heard
// of, older than the one it carries) are still official and are upgraded.
func TestOfficialRulesUpgradeTrustsAnOlderStamp(t *testing.T) {
	newer, want := newerOfficialRules(t)
	local := parseOfficialRules(t, embeddedOfficialRules(t))
	local.Content = "- DOMAIN-SUFFIX,only-in-an-unknown-release.example,DIRECT\n" + local.Content
	local.Official = &officialRulesStamp{
		Serial:        want.Official.Serial - 1,
		ContentSHA256: officialContentSHA256(local.Content),
		OrderSHA256:   officialOrderSHA256(local.ProxyGroupOrder),
	}
	dir := writeOfficialRules(t, resaved(t, local))
	if err := upgradeOfficialRulesTo(dir, newer); err != nil {
		t.Fatal(err)
	}
	if _, got := readOfficialRules(t, dir); got.Content != want.Content || got.Official.Serial != want.Official.Serial {
		t.Fatal("rules under an older, matching stamp were not upgraded")
	}
}

// Members or options kept for a group the new release no longer has would be
// dropped by the next save. That is for the administrator to decide.
func TestOfficialRulesUpgradeStopsAtSettingsForARemovedGroup(t *testing.T) {
	newer, _ := newerOfficialRules(t)
	for _, field := range []string{"members", "options"} {
		t.Run(field, func(t *testing.T) {
			local := parseOfficialRules(t, embeddedOfficialRules(t))
			local.Content = strings.Replace(local.Content, "- ", "- DOMAIN,gone.example,🪦 旧分组 Gone\n- ", 1)
			local.ProxyGroupOrder = append(slices.Clone(local.ProxyGroupOrder), "🪦 旧分组 Gone")
			local.Official = &officialRulesStamp{
				Serial:        0,
				ContentSHA256: officialContentSHA256(local.Content),
				OrderSHA256:   officialOrderSHA256(local.ProxyGroupOrder),
			}
			if field == "members" {
				local.ProxyGroupMembers = map[string]any{"🪦 旧分组 Gone": []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
			} else {
				local.ProxyGroupOptions = map[string]any{"🪦 旧分组 Gone": map[string]any{"type": "url-test"}}
			}
			before := resaved(t, local)
			dir := writeOfficialRules(t, before)
			if err := upgradeOfficialRulesTo(dir, newer); err != nil {
				t.Fatal(err)
			}
			if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, before) {
				t.Fatal("the rules were replaced although local settings refer to a removed group")
			}
		})
	}
}

// Current rules in a file without a stamp (saved by an older build) get the
// stamp, so the next release recognises them without a table entry.
func TestOfficialRulesAreClaimedWhenTheStampIsMissing(t *testing.T) {
	embedded := embeddedOfficialRules(t)
	want := parseOfficialRules(t, embedded)
	local := want
	local.Official = nil
	local.DirectSubscriptionDomain = true
	order := slices.Clone(local.ProxyGroupOrder)
	slices.Reverse(order)
	local.ProxyGroupOrder = order
	dir := writeOfficialRules(t, resaved(t, local))
	if err := Ensure(dir); err != nil {
		t.Fatal(err)
	}
	_, got := readOfficialRules(t, dir)
	if got.Official == nil || got.Official.Serial != want.Official.Serial || got.Official.ContentSHA256 != want.Official.ContentSHA256 {
		t.Fatalf("stamp = %+v", got.Official)
	}
	if got.Official.OrderSHA256 != want.Official.OrderSHA256 {
		t.Fatalf("the stamp must name the official order, got %s", got.Official.OrderSHA256)
	}
	if got.Content != want.Content || !got.DirectSubscriptionDomain || !slices.Equal(got.ProxyGroupOrder, order) {
		t.Fatal("claiming changed something other than the stamp")
	}
}

// Earlier official releases reach the embedded rules through Ensure even after
// a save from the panel re-serialised the file. (The step between 🎬 葫芦视频 Hulu
// and the 💬 Ai平台 move never shipped on its own, so its order is not among the
// historical ones and it is not listed.)
func TestEnsureUpgradesResavedHistoricalRules(t *testing.T) {
	current := embeddedOfficialRules(t)
	want := parseOfficialRules(t, current)
	withoutStamp := rulesBeforeOfficialStamp(t, lastRulesMaintainedHere(t))
	for name, body := range map[string][]byte{
		"before the stamp":         withoutStamp,
		"before 🎬 葫芦视频 Hulu":       rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, withoutStamp)),
		"before the Google names":  rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, withoutStamp))),
		"before the Tencent CIDRs": rulesBeforeTencentCIDRs(t, rulesBeforeGoogleProxy(t, rulesBeforeHuluGroup(t, rulesBeforeAIGroupMoved(t, withoutStamp)))),
	} {
		t.Run(name, func(t *testing.T) {
			local := parseOfficialRules(t, body)
			local.DirectSubscriptionDomain = true
			dir := writeOfficialRules(t, resaved(t, local))
			if err := Ensure(dir); err != nil {
				t.Fatal(err)
			}
			_, got := readOfficialRules(t, dir)
			if got.Content != want.Content {
				t.Fatal("rules were not upgraded")
			}
			if !slices.Equal(got.ProxyGroupOrder, want.ProxyGroupOrder) {
				t.Fatalf("order = %v", got.ProxyGroupOrder)
			}
			if got.Official == nil || *got.Official != *want.Official || !got.DirectSubscriptionDomain {
				t.Fatalf("stamp = %+v, direct_subscription_domain = %v", got.Official, got.DirectSubscriptionDomain)
			}
		})
	}
}

// An installation that holds nothing of its own gets the release file itself,
// comments and layout included, as the whole-file upgrade always gave it.
func TestOfficialRulesUpgradeWritesTheReleaseItselfWhenNothingIsLocal(t *testing.T) {
	newer, _ := newerOfficialRules(t)
	for name, body := range map[string][]byte{
		"embedded file":       embeddedOfficialRules(t),
		"CRLF checkout":       []byte(strings.ReplaceAll(string(embeddedOfficialRules(t)), "\n", "\r\n")),
		"saved without edits": resaved(t, parseOfficialRules(t, embeddedOfficialRules(t))),
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeOfficialRules(t, body)
			if err := upgradeOfficialRulesTo(dir, newer); err != nil {
				t.Fatal(err)
			}
			if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, newer) {
				t.Fatal("the installed file is not the release file")
			}
		})
	}
}

// A rewritten file keeps the rules one per line. The encoder alone would put
// all of them on a single quoted line that nobody can read or edit by hand.
func TestOfficialRulesUpgradeKeepsTheRulesReadable(t *testing.T) {
	newer, want := newerOfficialRules(t)
	local := parseOfficialRules(t, embeddedOfficialRules(t))
	local.DirectSubscriptionDomain = true
	dir := writeOfficialRules(t, resaved(t, local))
	if err := upgradeOfficialRulesTo(dir, newer); err != nil {
		t.Fatal(err)
	}
	body, got := readOfficialRules(t, dir)
	if got.Content != want.Content {
		t.Fatal("rules were not replaced")
	}
	if !strings.Contains(string(body), "\ncontent: |\n  - ") {
		t.Fatal("the rules are not written as a literal block")
	}
	if lines := strings.Count(string(body), "\n"); lines < strings.Count(want.Content, "\n") {
		t.Fatalf("the file has %d lines for %d rules", lines, strings.Count(want.Content, "\n"))
	}
}

// A config directory that cannot be written (a read-only mount) must not stop
// the panel: the rules stay as they are.
func TestOfficialRulesUpgradeSurvivesAReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	newer, _ := newerOfficialRules(t)
	local := parseOfficialRules(t, embeddedOfficialRules(t))
	local.DirectSubscriptionDomain = true
	before := resaved(t, local)
	dir := writeOfficialRules(t, before)
	rules := filepath.Join(dir, "rulesets")
	if err := os.Chmod(rules, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(rules, 0o755) })
	if err := upgradeOfficialRulesTo(dir, newer); err != nil {
		t.Fatalf("a read-only directory must not be an error: %v", err)
	}
	if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, before) {
		t.Fatal("the rule set changed in a read-only directory")
	}
}

// A document this code cannot reproduce exactly is left alone, without error.
func TestOfficialRulesUpgradeLeavesAnAliasedDocumentAlone(t *testing.T) {
	newer, want := newerOfficialRules(t)
	local := parseOfficialRules(t, embeddedOfficialRules(t))
	before := []byte(strings.Replace(string(resaved(t, local)), "proxy_group_order:", "proxy_group_order: &order", 1) +
		"copy_of_order: *order\n")
	dir := writeOfficialRules(t, before)
	if err := upgradeOfficialRulesTo(dir, newer); err != nil {
		t.Fatalf("an aliased document must not be an error: %v", err)
	}
	// Either untouched, or upgraded into a document that still reads as the
	// release; never something in between.
	body, got := readOfficialRules(t, dir)
	if !bytes.Equal(body, before) && (got.Content != want.Content || got.Official == nil || *got.Official != *want.Official) {
		t.Fatal("the document was damaged")
	}
}

// Groups a file defines through sub-rules are its own: they keep their place
// in the order and their members do not hold the upgrade back.
func TestOfficialRulesUpgradeKeepsGroupsOfSubRules(t *testing.T) {
	newer, want := newerOfficialRules(t)
	local := parseOfficialRules(t, embeddedOfficialRules(t))
	const own = "🧩 子规则分组 Own"
	local.ProxyGroupOrder = slices.Insert(slices.Clone(local.ProxyGroupOrder), 1, own)
	local.ProxyGroupMembers = map[string]any{own: []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
	body := string(resaved(t, local))
	body = strings.Replace(body, "\ncontent:", "\nmihomo_sub_rules:\n  - name: own\n    content: \"- MATCH,"+own+"\"\ncontent:", 1)
	dir := writeOfficialRules(t, []byte(body))
	if err := upgradeOfficialRulesTo(dir, newer); err != nil {
		t.Fatal(err)
	}
	after, got := readOfficialRules(t, dir)
	if got.Content != want.Content {
		t.Fatal("rules were not replaced")
	}
	if len(got.ProxyGroupOrder) < 2 || got.ProxyGroupOrder[1] != own || !slices.Contains(got.ProxyGroupOrder, "🧪 新增分组 Added") {
		t.Fatalf("order = %v", got.ProxyGroupOrder)
	}
	if len(got.ProxyGroupMembers) != 1 || !strings.Contains(string(after), "mihomo_sub_rules:") {
		t.Fatal("the sub-rules or the members of their group were lost")
	}
}

// In an arranged order, a group the release dropped leaves, and a group the
// release puts first goes first.
func TestOfficialRulesUpgradeMergeHandlesDroppedAndLeadingGroups(t *testing.T) {
	have := officialRulesView{ProxyGroupOrder: []string{"C", "Gone", "A", "B", "A"}}
	got := mergeOfficialOrder(have, []string{"New1", "New2", "A", "B", "New3", "C"}, false, nil)
	want := []string{"New1", "New2", "C", "A", "B", "New3"}
	if !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

// The embedded rules are a release of the rules repository, taken as published
// (deploy/sync-rules.mjs). rules.lock.json records which one. An edit made here
// by hand would be lost at the next sync and would make this build's rules
// differ from the release whose serial they carry, so it is rejected.
func TestEmbeddedRulesAreThePublishedRelease(t *testing.T) {
	raw, err := os.ReadFile("rules.lock.json")
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Repository string `json:"repository"`
		Serial     int    `json:"serial"`
		File       string `json:"file"`
		SHA256     string `json:"sha256"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	if lock.Repository == "" || lock.File == "" || lock.Serial < 1 {
		t.Fatalf("rules.lock.json is incomplete: %+v", lock)
	}
	embedded := embeddedOfficialRules(t)
	if got := testSHA256(embedded); got != lock.SHA256 {
		t.Fatalf("the embedded rules hash to %s, rules.lock.json says %s: change the rules in %s "+
			"and take the new release with deploy/sync-rules.mjs", got, lock.SHA256, lock.Repository)
	}
	if doc := parseOfficialRules(t, embedded); doc.Official == nil || doc.Official.Serial != lock.Serial {
		t.Fatalf("the embedded rules carry stamp %+v, rules.lock.json says serial %d", doc.Official, lock.Serial)
	}
}

// ApplyOfficialRules is the same upgrade for a release that did not come with
// the binary. It says what it did, and a dry run says it without writing.
func TestApplyOfficialRulesReportsWhatItDid(t *testing.T) {
	newer, want := newerOfficialRules(t)
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	local := embedded
	local.DirectSubscriptionDomain = true
	before := resaved(t, local)
	dir := writeOfficialRules(t, before)

	got, err := ApplyOfficialRules(dir, newer, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OfficialRulesUpdate || got.Written || got.From != embedded.Official.Serial || got.To != want.Official.Serial {
		t.Fatalf("dry run = %+v", got)
	}
	if got.AddedRules != 1 || got.RemovedRules != 0 || !slices.Equal(got.AddedGroups, []string{"🧪 新增分组 Added"}) || len(got.RemovedGroups) != 0 {
		t.Fatalf("dry run summary = %+v", got)
	}
	if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, before) {
		t.Fatal("a dry run wrote the rule set")
	}

	got, err = ApplyOfficialRules(dir, newer, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.Outcome != OfficialRulesUpdate || !got.Written {
		t.Fatalf("apply = %+v", got)
	}
	if _, after := readOfficialRules(t, dir); after.Content != want.Content || !after.DirectSubscriptionDomain {
		t.Fatal("the release was not applied over the local settings")
	}
	if got, _ := ApplyOfficialRules(dir, newer, false); got.Outcome != OfficialRulesCurrent || got.Written {
		t.Fatalf("second apply = %+v", got)
	}
	if got, _ := ApplyOfficialRules(dir, embeddedOfficialRules(t), false); got.Outcome != OfficialRulesNewer || got.Written {
		t.Fatalf("older release = %+v", got)
	}
}

func TestApplyOfficialRulesNamesWhyItDidNot(t *testing.T) {
	newer, _ := newerOfficialRules(t)

	edited := parseOfficialRules(t, embeddedOfficialRules(t))
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + edited.Content
	dir := writeOfficialRules(t, resaved(t, edited))
	if got, err := ApplyOfficialRules(dir, newer, false); err != nil || got.Outcome != OfficialRulesEdited || got.Written {
		t.Fatalf("edited rules = %+v, %v", got, err)
	}

	orphan := parseOfficialRules(t, embeddedOfficialRules(t))
	orphan.ProxyGroupMembers = map[string]any{"🗑 不存在 Gone": []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
	dir = writeOfficialRules(t, resaved(t, orphan))
	if got, err := ApplyOfficialRules(dir, newer, true); err != nil || got.Outcome != OfficialRulesBlocked || !strings.Contains(got.Detail, "🗑 不存在 Gone") {
		t.Fatalf("orphan settings = %+v, %v", got, err)
	}

	// A release that does not match its own stamp is the caller's error, not
	// a state of the installation.
	broken := []byte(strings.Replace(string(newer), "added.example", "other.example", 1))
	dir = writeOfficialRules(t, embeddedOfficialRules(t))
	if _, err := ApplyOfficialRules(dir, broken, false); err == nil {
		t.Fatal("a release that does not match its stamp was accepted")
	}
	if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, embeddedOfficialRules(t)) {
		t.Fatal("a refused release changed the rule set")
	}
}

func TestInspectOfficialRules(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	dir := writeOfficialRules(t, embeddedOfficialRules(t))
	if got := InspectOfficialRules(dir); !got.Official || got.Serial != embedded.Official.Serial {
		t.Fatalf("pristine = %+v", got)
	}
	if EmbeddedOfficialRulesSerial() != embedded.Official.Serial {
		t.Fatalf("embedded serial = %d", EmbeddedOfficialRulesSerial())
	}

	edited := embedded
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + edited.Content
	dir = writeOfficialRules(t, resaved(t, edited))
	if got := InspectOfficialRules(dir); got.Official {
		t.Fatalf("edited = %+v", got)
	}

	// Rules from before stamps are official, of a release older than any serial.
	old := parseOfficialRules(t, lastRulesMaintainedHere(t))
	old.Official = nil
	dir = writeOfficialRules(t, resaved(t, old))
	if got := InspectOfficialRules(dir); !got.Official || got.Serial != 0 {
		t.Fatalf("stampless = %+v", got)
	}
}

// A draft from before an update, saved over it on purpose, puts this build's
// own rules under a newer stamp. They are still an official release: the
// build knows its own rules whatever stamp sits beside them.
func TestThisBuildsRulesAreOfficialUnderAnyStamp(t *testing.T) {
	newer, want := newerOfficialRules(t)
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	mixed := embedded
	mixed.Official = want.Official
	dir := writeOfficialRules(t, resaved(t, mixed))
	if got := InspectOfficialRules(dir); !got.Official || got.Serial != embedded.Official.Serial {
		t.Fatalf("inspect = %+v", got)
	}
	got, err := ApplyOfficialRules(dir, newer, false)
	if err != nil || got.Outcome != OfficialRulesUpdate || !got.Written || got.From != embedded.Official.Serial {
		t.Fatalf("apply = %+v, %v", got, err)
	}
	if _, after := readOfficialRules(t, dir); after.Content != want.Content {
		t.Fatal("rules were not replaced")
	}
}

// Edited rules can be put back to the official ones on request. The
// administrator's own lines are not lost: they move into a marked block above
// the official rules, where they are still evaluated first, and the groups
// they target keep their place, members and options.
func TestReplaceEditedRulesKeepsOwnLinesInABlock(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	edited := embedded
	at := strings.Index(embedded.Content, "\n- ") + 1
	edited.Content = "# why this group exists\n- DOMAIN,tw-auto.invalid,🧩 自建 Mine\n" + embedded.Content[:at] + "- DOMAIN,mine.example,DIRECT\n" + embedded.Content[at:]
	edited.ProxyGroupOrder = slices.Insert(slices.Clone(embedded.ProxyGroupOrder), 1, "🧩 自建 Mine")
	edited.ProxyGroupMembers = map[string]any{
		"🚀 节点选择":    []any{map[string]any{"kind": "proxy_group", "value": "🧩 自建 Mine"}},
		"🧩 自建 Mine": []any{map[string]any{"kind": "builtin", "value": "DIRECT"}},
	}
	edited.DirectSubscriptionDomain = true
	dir := writeOfficialRules(t, resaved(t, edited))
	before, _ := readOfficialRules(t, dir)

	dry, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), true)
	if err != nil || dry.Outcome != OfficialRulesUpdate || dry.Written || !dry.ReplacesEdited {
		t.Fatalf("dry run = %+v, %v", dry, err)
	}
	if !slices.Equal(dry.KeptRuleLines, []string{"- DOMAIN,tw-auto.invalid,🧩 自建 Mine", "- DOMAIN,mine.example,DIRECT"}) || dry.KeptRules != 2 || dry.RemovedRules != 0 || len(dry.RemovedGroups) != 0 {
		t.Fatalf("kept %q, removed groups %q", dry.KeptRuleLines, dry.RemovedGroups)
	}
	if after, _ := readOfficialRules(t, dir); !bytes.Equal(after, before) {
		t.Fatal("a dry run wrote")
	}

	got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written {
		t.Fatalf("replace = %+v, %v", got, err)
	}
	_, after := readOfficialRules(t, dir)
	own, official := splitOwnRules(after.Content)
	if official != embedded.Content || *after.Official != *embedded.Official {
		t.Fatal("the official part or the stamp is not the release's")
	}
	for _, want := range []string{"# why this group exists\n- DOMAIN,tw-auto.invalid,🧩 自建 Mine\n", "- DOMAIN,mine.example,DIRECT\n"} {
		if !strings.Contains(own, want) {
			t.Fatalf("own block lacks %q:\n%s", want, own)
		}
	}
	if !slices.Equal(after.ProxyGroupOrder, edited.ProxyGroupOrder) || len(after.ProxyGroupMembers) != 2 || !after.DirectSubscriptionDomain {
		t.Fatalf("order, members or switches were lost: %+v", after.ProxyGroupOrder)
	}
	if got := InspectOfficialRules(dir); !got.Official || got.Serial != embedded.Official.Serial || got.OwnRules != 2 {
		t.Fatalf("inspect = %+v", got)
	}

	// From here on it is an ordinary official rule set: the next release
	// replaces the official part and leaves the block, its group and the
	// settings alone.
	newer, want := newerOfficialRules(t)
	up, err := ApplyOfficialRules(dir, newer, false)
	if err != nil || !up.Written || up.From != embedded.Official.Serial || up.ReplacesEdited {
		t.Fatalf("update = %+v, %v", up, err)
	}
	_, after = readOfficialRules(t, dir)
	ownAfter, official := splitOwnRules(after.Content)
	if ownAfter != own || official != want.Content || *after.Official != *want.Official {
		t.Fatal("the update did not keep the block or did not take the release")
	}
	if !slices.Contains(after.ProxyGroupOrder, "🧩 自建 Mine") || !slices.Contains(after.ProxyGroupOrder, "🧪 新增分组 Added") || len(after.ProxyGroupMembers) != 2 {
		t.Fatalf("order after the update = %q", after.ProxyGroupOrder)
	}
	// Editing inside the block keeps the rule set official; editing below it
	// does not.
	inBlock := after
	inBlock.Content = strings.Replace(after.Content, "- DOMAIN,mine.example,DIRECT\n", "- DOMAIN,mine.example,DIRECT\n- DOMAIN,more.example,DIRECT\n", 1)
	dir = writeOfficialRules(t, resaved(t, inBlock))
	if got := InspectOfficialRules(dir); !got.Official || got.OwnRules != 3 {
		t.Fatalf("after an edit inside the block: %+v", got)
	}
	below := after
	below.Content = after.Content + "- DOMAIN,below.example,DIRECT\n"
	dir = writeOfficialRules(t, resaved(t, below))
	if got := InspectOfficialRules(dir); got.Official {
		t.Fatalf("after an edit below the block: %+v", got)
	}
}

// A catch-all of the administrator's own cannot move above the official rules:
// there it would take every connection. It is removed, and reported.
func TestReplaceEditedRulesDoesNotLiftACatchAll(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	edited := embedded
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + embedded.Content + "- MATCH,DIRECT\n"
	dir := writeOfficialRules(t, resaved(t, edited))
	got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || got.KeptRules != 1 || got.RemovedRules != 1 || !slices.Equal(got.RemovedRuleLines, []string{"- MATCH,DIRECT"}) {
		t.Fatalf("replace = %+v, %v", got, err)
	}
	_, after := readOfficialRules(t, dir)
	if own, _ := splitOwnRules(after.Content); strings.Contains(own, "MATCH") || !strings.Contains(own, "mine.example") {
		t.Fatalf("own block:\n%s", own)
	}
}

// Rules edited long ago still hold lines official releases have since dropped
// or sent elsewhere. Those are old official lines, not the administrator's:
// kept above the new rules they would overrule every correction made since.
func TestReplaceEditedRulesDoesNotKeepOldOfficialLines(t *testing.T) {
	old := parseOfficialRules(t, rulesBeforeCleanup(t))
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	have, _ := ruleItems(embedded.Content)
	now := map[string]bool{}
	for _, item := range have {
		now[item.value] = true
	}
	items, ok := ruleItems(old.Content)
	if !ok {
		t.Fatal("the old release does not parse")
	}
	gone := 0
	for _, item := range items {
		if !now[item.value] {
			gone++
			if !withdrawnOfficialRules()[item.value] {
				t.Fatalf("%q left the official rules and is not in official_rules_withdrawn.txt", item.value)
			}
		}
	}
	if gone == 0 {
		t.Fatal("the old release has no line the embedded one lacks: the test proves nothing")
	}

	edited := old
	edited.Official = nil
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + old.Content
	dir := writeOfficialRules(t, resaved(t, edited))
	got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || !slices.Equal(got.KeptRuleLines, []string{"- DOMAIN,mine.example,DIRECT"}) || got.RemovedRules < gone {
		// The old release repeats some lines, so more may go than differ.
		t.Fatalf("replace = outcome %s written %v kept %d %q removed %d (want at least %d), %v", got.Outcome, got.Written, got.KeptRules, got.KeptRuleLines, got.RemovedRules, gone, err)
	}
	// A second time there is nothing left to do.
	if again, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false); err != nil || again.Outcome != OfficialRulesCurrent || again.Written {
		t.Fatalf("second replace = %+v, %v", again, err)
	}
}

// Rules edited from the very release being put back are compared with it line
// for line: a line of the administrator's own is kept even when it reads like
// one an older release had, and so is a second copy of an official line.
func TestReplaceEditedRulesKnowsItsOwnBase(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	var once string
	for rule := range withdrawnOfficialRules() {
		if !embeddedOfficialRuleValues()[rule] && !isCatchAllRule(rule) {
			once = "- " + rule
			break
		}
	}
	items, _ := ruleItems(embedded.Content)
	copied := items[len(items)/2].raw
	edited := embedded // the stamp stays: the panel carries it through a save
	edited.Content = once + "\n" + copied + "\n" + embedded.Content
	dir := writeOfficialRules(t, resaved(t, edited))
	got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || !slices.Equal(got.KeptRuleLines, []string{once, copied}) || got.RemovedRules != 0 {
		t.Fatalf("replace = %s kept %q removed %d, %v", got.Outcome, got.KeptRuleLines, got.RemovedRules, err)
	}

	// Without the stamp the base is unknown: a line that reads like an
	// official one, old or current, counts as official, and the result says
	// how many such lines went.
	edited.Official = nil
	dir = writeOfficialRules(t, resaved(t, edited))
	got, err = ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || got.KeptRules != 0 || got.RemovedRules != 2 {
		t.Fatalf("unstamped replace = %s kept %q removed %d, %v", got.Outcome, got.KeptRuleLines, got.RemovedRules, err)
	}
}

// A block the administrator emptied, or left with only a note, is still a
// block: updates go on.
func TestOfficialRulesUpdateWithAnEmptyBlock(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	newer, want := newerOfficialRules(t)
	for name, block := range map[string]string{
		"empty": ownRulesBegin + "\n" + ownRulesEnd + "\n",
		"note":  ownRulesBegin + "\n# my note\n\n" + ownRulesEnd + "\n",
	} {
		have := embedded
		have.Content = block + embedded.Content
		dir := writeOfficialRules(t, resaved(t, have))
		if got := InspectOfficialRules(dir); !got.Official || got.OwnRules != 0 {
			t.Fatalf("%s: inspect = %+v", name, got)
		}
		got, err := ApplyOfficialRules(dir, newer, false)
		_, after := readOfficialRules(t, dir)
		if err != nil || !got.Written || after.Content != block+want.Content {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
	}
}

// The stamp beside edited rules can be wrong: a draft opened on one release
// and saved over the next carries the newer stamp on the older body. Lines the
// newer release dropped must not pass for the administrator's own then.
func TestReplaceEditedRulesDoesNotTrustAStampTheBodyContradicts(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	var old string
	for rule := range withdrawnOfficialRules() {
		if !embeddedOfficialRuleValues()[rule] && !isCatchAllRule(rule) {
			old = "- " + rule
			break
		}
	}
	items, _ := ruleItems(embedded.Content)
	lacking := strings.Replace(embedded.Content, items[len(items)/2].raw+"\n", "", 1)
	edited := embedded // stamped as the embedded release
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + old + "\n" + lacking
	dir := writeOfficialRules(t, resaved(t, edited))
	got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || !slices.Equal(got.KeptRuleLines, []string{"- DOMAIN,mine.example,DIRECT"}) || got.RemovedRules != 1 {
		t.Fatalf("replace = %s kept %q removed %d, %v", got.Outcome, got.KeptRuleLines, got.RemovedRules, err)
	}
}

// What is written must read as the block's rules followed by the release's.
// A block indented unlike the release would make one list item of them all.
func TestOfficialRulesRefuseABlockThatDoesNotJoinTheRelease(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	_, newer := newerOfficialRules(t)
	for name, block := range map[string]string{
		"indented": "  " + ownRulesBegin + "\n  - DOMAIN,mine.example,DIRECT\n  " + ownRulesEnd + "\n",
		"folded":   ownRulesBegin + "\n- >-\n  DOMAIN,mine.example,DIRECT\n" + ownRulesEnd + "\n",
	} {
		have := embedded
		have.Content = block + embedded.Content
		dir := writeOfficialRules(t, resaved(t, have))
		before, _ := readOfficialRules(t, dir)
		got, err := ApplyOfficialRules(dir, resaved(t, newer), false)
		after, _ := readOfficialRules(t, dir)
		if err != nil || got.Written || got.Outcome == OfficialRulesUpdate || !bytes.Equal(before, after) {
			t.Fatalf("%s: %+v, %v", name, got, err)
		}
	}
}

// Rules are YAML list items: what a line says is its value, however it is
// quoted or commented.
func TestReplaceEditedRulesReadsRulesAsYAML(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	edited := embedded
	edited.Content = "- \"DOMAIN,a.example,🧩 自建 Mine\"\n- DOMAIN,b.example,🧩 自建 Mine # why\n- 'IP-CIDR,0.0.0.0/0,DIRECT'\n" +
		embedded.Content + "- 'MATCH,DIRECT'\n"
	edited.ProxyGroupOrder = append(slices.Clone(embedded.ProxyGroupOrder), "🧩 自建 Mine")
	edited.ProxyGroupMembers = map[string]any{"🧩 自建 Mine": []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
	dir := writeOfficialRules(t, resaved(t, edited))
	got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || got.KeptRules != 2 || len(got.RemovedGroups) != 0 ||
		!slices.Equal(got.RemovedRuleLines, []string{"- 'IP-CIDR,0.0.0.0/0,DIRECT'", "- 'MATCH,DIRECT'"}) {
		t.Fatalf("replace = outcome %s %q written %v kept %q removed %q groups -%q, %v", got.Outcome, got.Detail, got.Written, got.KeptRuleLines, got.RemovedRuleLines, got.RemovedGroups, err)
	}
	_, after := readOfficialRules(t, dir)
	if own, _ := splitOwnRules(after.Content); strings.Contains(own, "MATCH") || strings.Contains(own, "0.0.0.0/0") || !slices.Contains(after.ProxyGroupOrder, "🧩 自建 Mine") {
		t.Fatalf("own block:\n%s\norder %q", own, after.ProxyGroupOrder)
	}

	// A rule spread over several lines cannot be moved line by line: nothing
	// is written, and the reason names it.
	for _, odd := range []string{"- >-\n  DOMAIN,folded.example,DIRECT\n", "- DOMAIN,two.example,\n  DIRECT\n", "[\"DOMAIN,flow.example,DIRECT\"]\n"} {
		edited.Content = odd + embedded.Content
		if strings.HasPrefix(odd, "[") {
			edited.Content = odd
		}
		dir = writeOfficialRules(t, resaved(t, edited))
		if got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false); err != nil || got.Outcome != OfficialRulesBlocked || got.Written {
			t.Fatalf("%q: %+v, %v", odd, got.Outcome, err)
		}
	}
}

// Rules edited from a release newer than the one offered cannot be told from
// lines of the administrator's own by this build.
func TestReplaceEditedRulesRefusesANewerBase(t *testing.T) {
	_, newer := newerOfficialRules(t)
	newer.Content = "- DOMAIN,mine.example,DIRECT\n" + newer.Content // the stamp still names the newer release
	dir := writeOfficialRules(t, resaved(t, newer))
	if got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false); err != nil || got.Outcome != OfficialRulesBlocked || got.Written || !strings.Contains(got.Detail, "newer") {
		t.Fatalf("replace = %+v, %v", got, err)
	}
}

// A group that only the own-rules block targets stays in the order when a
// release that no longer has it arrives, also when the order was never
// rearranged.
func TestOfficialRulesUpdateKeepsAGroupTheBlockTargets(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))
	const gone = "🧓 旧分组 Old"
	older := embedded
	older.ProxyGroupOrder = append(slices.Clone(embedded.ProxyGroupOrder), gone)
	body := "- DOMAIN,old.example," + gone + "\n" + embedded.Content
	older.Official = &officialRulesStamp{Serial: embedded.Official.Serial - 1, ContentSHA256: officialContentSHA256(body), OrderSHA256: officialOrderSHA256(older.ProxyGroupOrder)}
	// No newline after the closing marker's rule body would glue the two.
	older.Content = ownRulesBegin + "\n- DOMAIN,mine.example," + gone + "\n" + ownRulesEnd + "\n" + body
	older.ProxyGroupMembers = map[string]any{gone: []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
	dir := writeOfficialRules(t, resaved(t, older))
	got, err := ApplyOfficialRules(dir, embeddedOfficialRules(t), false)
	if err != nil || !got.Written || len(got.RemovedGroups) != 0 {
		t.Fatalf("update = %+v, %v", got, err)
	}
	_, after := readOfficialRules(t, dir)
	if !slices.Equal(after.ProxyGroupOrder, older.ProxyGroupOrder) || len(after.ProxyGroupMembers) != 1 {
		t.Fatalf("order after = %q", after.ProxyGroupOrder)
	}
}

func TestSplitOwnRules(t *testing.T) {
	block := ownRulesBegin + "\n- DOMAIN,a.example,DIRECT\n" + ownRulesEnd + "\n"
	for name, tc := range map[string]struct{ in, own, official string }{
		"no block":       {"- MATCH,X\n", "", "- MATCH,X\n"},
		"block":          {block + "- MATCH,X\n", block, "- MATCH,X\n"},
		"crlf":           {strings.ReplaceAll(block+"- MATCH,X\n", "\n", "\r\n"), strings.ReplaceAll(block, "\n", "\r\n"), "- MATCH,X\r\n"},
		"not at the top": {"- MATCH,X\n" + block, "", "- MATCH,X\n" + block},
		"never closed":   {ownRulesBegin + "\n- MATCH,X\n", "", ownRulesBegin + "\n- MATCH,X\n"},
		"ends the body":  {strings.TrimSuffix(block, "\n"), block, ""},
	} {
		if own, official := splitOwnRules(tc.in); own != tc.own || official != tc.official {
			t.Errorf("%s: own %q official %q", name, own, official)
		}
	}
}

func TestReplaceEditedRulesRefusesWhatItWouldBreak(t *testing.T) {
	embedded := parseOfficialRules(t, embeddedOfficialRules(t))

	// Members kept for a group that nothing targets any more would be lost.
	orphan := embedded
	orphan.Content = "- DOMAIN,mine.example,DIRECT\n" + embedded.Content
	orphan.ProxyGroupMembers = map[string]any{"🗑 不存在 Gone": []any{map[string]any{"kind": "builtin", "value": "DIRECT"}}}
	dir := writeOfficialRules(t, resaved(t, orphan))
	if got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false); err != nil || got.Outcome != OfficialRulesBlocked || got.Written || !strings.Contains(got.Detail, "🗑 不存在 Gone") {
		t.Fatalf("orphan members = %+v, %v", got, err)
	}

	// Rules that are official are not this function's business: nothing to
	// replace, and no detour around the serial order.
	dir = writeOfficialRules(t, embeddedOfficialRules(t))
	if got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false); err != nil || got.Outcome != OfficialRulesCurrent || got.Written {
		t.Fatalf("official rules = %+v, %v", got, err)
	}
	newer, _ := newerOfficialRules(t)
	dir = writeOfficialRules(t, newer)
	if got, err := ReplaceWithOfficialRules(dir, embeddedOfficialRules(t), false); err != nil || got.Outcome != OfficialRulesNewer || got.Written {
		t.Fatalf("newer official rules = %+v, %v", got, err)
	}
}

// The update that nobody asked for never replaces edited rules.
func TestApplyOfficialRulesStillLeavesEditedRulesAlone(t *testing.T) {
	edited := parseOfficialRules(t, embeddedOfficialRules(t))
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + edited.Content
	dir := writeOfficialRules(t, resaved(t, edited))
	newer, _ := newerOfficialRules(t)
	if got, err := ApplyOfficialRules(dir, newer, false); err != nil || got.Outcome != OfficialRulesEdited || got.Written || got.ReplacesEdited {
		t.Fatalf("apply = %+v, %v", got, err)
	}
}

// The caller can look at the rule set before and after, and stop the write:
// the panel checks there that no group setting comes to point at nothing.
func TestApplyOfficialRulesWithLetsTheCallerRefuse(t *testing.T) {
	newer, _ := newerOfficialRules(t)
	dir := writeOfficialRules(t, embeddedOfficialRules(t))
	var before, after []byte
	opts := OfficialRulesOptions{Check: func(b, a []byte) error {
		before, after = b, a
		return errors.New("🎥 奈飞视频 would lose its only member")
	}}
	got, err := ApplyOfficialRulesWith(dir, newer, opts)
	if err != nil || got.Outcome != OfficialRulesBlocked || got.Written || !strings.Contains(got.Detail, "would lose its only member") {
		t.Fatalf("refused = %+v, %v", got, err)
	}
	if !bytes.Equal(before, embeddedOfficialRules(t)) || !bytes.Equal(after, newer) {
		t.Fatal("the check did not see the installed file and the file to write")
	}
	if now, _ := readOfficialRules(t, dir); !bytes.Equal(now, embeddedOfficialRules(t)) {
		t.Fatal("a refused update wrote")
	}
	// A dry run asks the same question, so the preview says the same thing.
	opts.DryRun = true
	if got, _ := ApplyOfficialRulesWith(dir, newer, opts); got.Outcome != OfficialRulesBlocked {
		t.Fatalf("dry run = %+v", got)
	}
}

// What was previewed is what is replaced: a rule set that changed in between
// is left alone.
func TestReplaceRefusesARuleSetThatChangedSinceThePreview(t *testing.T) {
	edited := parseOfficialRules(t, embeddedOfficialRules(t))
	edited.Content = "- DOMAIN,mine.example,DIRECT\n" + edited.Content
	dir := writeOfficialRules(t, resaved(t, edited))
	dry, err := ApplyOfficialRulesWith(dir, embeddedOfficialRules(t), OfficialRulesOptions{DryRun: true, ReplaceEdited: true})
	if err != nil || dry.Outcome != OfficialRulesUpdate || len(dry.InstalledSHA256) != 64 {
		t.Fatalf("dry run = %+v, %v", dry, err)
	}
	edited.Content = "- DOMAIN,later.example,DIRECT\n" + edited.Content
	if err := os.WriteFile(filepath.Join(dir, officialRulesRelPath), resaved(t, edited), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ApplyOfficialRulesWith(dir, embeddedOfficialRules(t), OfficialRulesOptions{ReplaceEdited: true, ExpectSHA256: dry.InstalledSHA256})
	if err != nil || got.Outcome != OfficialRulesBlocked || got.Written || !strings.Contains(got.Detail, "changed") {
		t.Fatalf("stale replace = %+v, %v", got, err)
	}
	if !strings.Contains(string(mustRead(t, filepath.Join(dir, officialRulesRelPath))), "later.example") {
		t.Fatal("the later save was overwritten")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
