package seed

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"

	applog "github.com/KazuhaHub/passwall-sub-panel/internal/pkg/log"
	"gopkg.in/yaml.v3"
)

// The official rule set is recognised by its rules, not by its file.
//
// upgradeManagedDefaults compares the SHA-256 of the whole file, so one save
// from the panel (a member, an option, a switch) re-serialises the file and the
// installation never receives a rule update again. Here only the `content`
// block decides: rules that are still an official release are replaced by the
// embedded release, and every other field stays as the administrator left it.
//
// A release names itself in the file:
//
//	official:
//	  serial: 12
//	  content_sha256: <digest of content>
//	  order_sha256: <digest of proxy_group_order>
//
// Rules are official when their digest equals the stamp beside them, or, for a
// file without a stamp, one of the digests of the releases made before stamps
// existed. Serials only grow, so an older build never replaces newer rules.
//
// Known limit: rules pasted back from an older official release are official
// rules, and are replaced at the next start like any others. To keep an older
// body, change something in it.
//
// Nothing here stops the panel from starting. A rule set that cannot be
// rewritten (a read-only config mount, a document this code will not
// reproduce exactly) is left as it is and the reason is logged.

const officialRulesFile = "rulesets/default-rules.yaml"

// officialRulesStamp is the `official` block of a rule set file.
type officialRulesStamp struct {
	Serial        int    `yaml:"serial"`
	ContentSHA256 string `yaml:"content_sha256"`
	OrderSHA256   string `yaml:"order_sha256"`
}

// officialContentSHA256 is the digest of a rule body. Line endings are
// normalised so a CRLF checkout of the same rules is the same release.
func officialContentSHA256(content string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.ReplaceAll(content, "\r\n", "\n"))))
}

// officialOrderSHA256 is the digest of a proxy_group_order.
func officialOrderSHA256(order []string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(order, "\n"))))
}

// historicalOfficialContentSHA256s are the rule bodies of the official
// releases up to the first one that carries a stamp, oldest first. A file with
// one of these bodies and no stamp is an official release older than any
// stamped one. Releases after the stamp need no entry here: the stamp names
// them.
//
// The list starts at the last release before the Claude coverage, the oldest
// one the whole-file chain upgraded on its own. The rules before it were only
// ever upgraded together with the Mihomo template (see
// upgradeUnmodifiedRoutingDefaults), and replacing them beside a template that
// was edited would leave half of a routing policy: they stay out.
//
// The list is closed. It ends with the rules of the first stamped release, so
// that a file saved by a build that dropped the stamp is still recognised.
var historicalOfficialContentSHA256s = []string{
	"ea566caa55f9b35ced806ea99e602a53b22603a4175aeeb4386636ae20511350",
	"9453bb5efe3d721c132223a1db0f2bf2f595d4b925d79b5a922541136cd485d1",
	"d7050b9a586fb97a15edbfb8942d5c9912ef07da74bd58e3dcb0b9cf57398b34",
	"644e04557a2d80dae306db8e97c3eb0d19081e89fecfa88e4abb167ad9e2ab9c",
	"aec81eec271a8de845663334e1b3e4bc1ad960c55bf9d8b1bb16f73e4f781954",
	"80633e55d365df50e02219eef1ee43dfaaaf6208a5f9c675d6858a5e3ba7097f",
	"5f086e6042675a23c53d3df7d8e21674515d3f226d48cde1b15c7e7aee4dbcf4",
	"747218cc01755107d91d21573bc2527d1247f23481ff6be02fe8c73ca9ba31e4",
	"52372fb0af14e8f4763e9970c8ff79a9340c3ea0bcecabff51e530a6b83533f7",
}

// historicalOfficialOrderSHA256s are the proxy_group_order lists of the same
// releases. An order that is still one of these was never rearranged, so it
// becomes the new official order outright instead of being merged into.
var historicalOfficialOrderSHA256s = []string{
	"7545e2f8655a3c7af423a0c918e1d8c8238925fb7888defcdbc9ba53de7f578f",
	"0e97a9e388ed39549e42b82c66934e74323c8669fbe0a69053f4de262ab6e2fb",
	"a06c214e90d86be10ef679ce39890892b2b8bd191aa3f4938139326af5219128",
	"7f6defba8b1d0c64c900913944ede4a990ea61629ff7e5e1930888d1a83da503",
	"7d7d64d7fa2ca411cfc80b2e27091cc7959377926c7c8184cf52c3dc01f8c678",
	"c0ded4d2cbf358542eb3be745d74179ca2f59e1c76a9a1b8c4b93384f500086b",
	"8033b33431486f76f66e9e085c5ddc948b01a7f5f629a586ba8ca98aea161b18",
	"199e7334ce835338b81cd0186125d96db54e5b9e30736ce6efcfae3fa499f2a1",
	"15f0ea6c5340e1974cfb7be716708c43b0a4c992a290a1991010cecde4ff2db5",
	"324d5a15d89e661c6a0184689c629a8e736dc1b3a796327ffe436a1cf6362b07",
}

// upgradeOfficialRules brings official rules in the installed rule set to the
// embedded release.
func upgradeOfficialRules(configDir string) error {
	body, err := defaultsFS.ReadFile("files/" + officialRulesFile)
	if err != nil {
		return fmt.Errorf("read managed default files/%s: %w", officialRulesFile, err)
	}
	return upgradeOfficialRulesTo(configDir, body)
}

// officialRulesView is what the upgrade reads from a rule set file. The file is
// edited as a node tree, so fields that are not listed here survive untouched.
type officialRulesView struct {
	Official               *officialRulesStamp  `yaml:"official"`
	ProxyGroupOrder        []string             `yaml:"proxy_group_order"`
	ProxyGroupMembers      map[string]yaml.Node `yaml:"proxy_group_members"`
	ProxyGroupOptions      map[string]yaml.Node `yaml:"proxy_group_options"`
	MihomoRules            string               `yaml:"mihomo_rules"`
	MihomoSubRules         yaml.Node            `yaml:"mihomo_sub_rules"`
	MihomoRematchOutbounds yaml.Node            `yaml:"mihomo_rematch_outbounds"`
	Content                string               `yaml:"content"`
}

// ownsGroups reports whether the file can define proxy groups outside its
// main rules: sub-rules and rematch outbounds name targets of their own.
func (v officialRulesView) ownsGroups() bool {
	return len(v.MihomoSubRules.Content) > 0 || len(v.MihomoRematchOutbounds.Content) > 0
}

// OfficialRulesOutcome says what taking a release did, or would do, to the
// installed rule set.
type OfficialRulesOutcome string

const (
	// OfficialRulesUpdate: the installed rules are an older official release
	// and the release replaces them.
	OfficialRulesUpdate OfficialRulesOutcome = "update"
	// OfficialRulesCurrent: the installed rules are this release.
	OfficialRulesCurrent OfficialRulesOutcome = "current"
	// OfficialRulesNewer: the installed rules are a later release.
	OfficialRulesNewer OfficialRulesOutcome = "newer"
	// OfficialRulesEdited: the rules were edited and belong to the
	// administrator.
	OfficialRulesEdited OfficialRulesOutcome = "edited"
	// OfficialRulesBlocked: the rules are official, but taking the release
	// would lose something or could not be written; Detail says what.
	OfficialRulesBlocked OfficialRulesOutcome = "blocked"
	// OfficialRulesUnreadable: the file is not a document this code handles.
	OfficialRulesUnreadable OfficialRulesOutcome = "unreadable"
)

// OfficialRulesResult is the report of ApplyOfficialRules.
type OfficialRulesResult struct {
	Outcome OfficialRulesOutcome
	// Written is true when the rule set file was replaced.
	Written bool
	// Detail explains a blocked outcome, in English, for a log or an
	// administrator.
	Detail string
	// From and To are the installed and the offered serial. From is 0 for
	// rules from before stamps and for edited rules.
	From, To int
	// What an update changes: rule lines only the release has, rule lines
	// only the installed file has, and the same for groups of the order.
	AddedRules, RemovedRules   int
	AddedGroups, RemovedGroups []string
	// ReplacesEdited is true when the installed rules were edited and the
	// caller asked for them to be replaced all the same
	// (ReplaceWithOfficialRules). The rule lines the release does not have
	// are the administrator's own: they move into the own-rules block above
	// the official rules, and KeptRuleLines lists the first of them.
	// A catch-all among them (MATCH) cannot move up, where it would take
	// every connection: it is removed, and RemovedRuleLines lists such lines.
	ReplacesEdited   bool
	KeptRules        int
	KeptRuleLines    []string
	RemovedRuleLines []string
	// InstalledSHA256 is the digest of the rule set file this result is
	// about. A preview hands it to the write that follows
	// (OfficialRulesOptions.ExpectSHA256).
	InstalledSHA256 string
}

// OfficialRulesOptions says how ApplyOfficialRulesWith takes a release.
type OfficialRulesOptions struct {
	// DryRun reports what would happen and writes nothing.
	DryRun bool
	// ReplaceEdited replaces an edited rule body too. Only on an
	// administrator's request; see ReplaceWithOfficialRules.
	ReplaceEdited bool
	// ExpectSHA256, when set, is the file the caller previewed. A rule set
	// that changed since is left alone.
	ExpectSHA256 string
	// Check sees the installed file and the file about to be written, and
	// stops the write by returning an error (the outcome is then blocked,
	// with the error as its detail). The panel checks there that no group
	// setting comes to point at nothing. A dry run asks it too.
	Check func(before, after []byte) error
}

// maxKeptRuleLines bounds KeptRuleLines: enough to recognise what moves, not
// a second copy of the rule set. The block itself takes every line.
const maxKeptRuleLines = 200

// The own-rules block: lines at the very top of the rule body, between these
// two comment lines, are the administrator's. Rules are first-match, so they
// are matched before the official rules below, and may target groups of their
// own. An official release never contains the block; what a release is
// compared with, and what an update replaces, is the body below it.
const (
	ownRulesBeginPrefix = "# >>> 自有规则 own rules"
	ownRulesEndPrefix   = "# <<< 自有规则 own rules"
	ownRulesBegin       = ownRulesBeginPrefix + "：官方更新时保留，并先于下面的官方规则匹配。Kept across official updates; matched before the official rules below."
	ownRulesEnd         = ownRulesEndPrefix
)

// splitOwnRules cuts a rule body into the own-rules block (through the line
// that closes it) and the body below. A body that does not open with the
// block, or never closes it, has none.
func splitOwnRules(content string) (own, official string) {
	first, _, _ := strings.Cut(content, "\n")
	if !strings.HasPrefix(strings.TrimSpace(first), ownRulesBeginPrefix) {
		return "", content
	}
	at := 0
	for at < len(content) {
		end := strings.IndexByte(content[at:], '\n')
		line, next := content[at:], len(content)
		if end >= 0 {
			line, next = content[at:at+end], at+end+1
		}
		if at > 0 && strings.HasPrefix(strings.TrimSpace(line), ownRulesEndPrefix) {
			own = content[:next]
			if !strings.HasSuffix(own, "\n") {
				own += "\n" // the block ends the body: what follows starts a line
			}
			return own, content[next:]
		}
		at = next
	}
	return "", content
}

// ruleItem is one rule of a rule body: the line it is written on and what it
// says. The body is a YAML list, so the value is the item's scalar, without
// quotes or a trailing comment.
type ruleItem struct {
	line  int // index into the body's lines
	raw   string
	value string
}

// ruleItems reads a rule body as the YAML list it is. ok is false when the
// body is not a list of one-line scalars, each on a line of its own (a folded
// or continued rule, a flow list): such a body cannot be taken apart line by
// line.
func ruleItems(body string) (items []ruleItem, ok bool) {
	if strings.TrimSpace(body) == "" {
		return nil, true
	}
	var root yaml.Node
	if yaml.Unmarshal([]byte(body), &root) != nil || len(root.Content) > 1 {
		return nil, false
	}
	if len(root.Content) == 0 {
		// Nothing but comments: no rules, which is fine.
		for _, line := range strings.Split(body, "\n") {
			if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
				return nil, false
			}
		}
		return nil, true
	}
	seq := root.Content[0]
	if seq.Kind != yaml.SequenceNode || seq.Style&yaml.FlowStyle != 0 {
		return nil, false
	}
	lines := strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")
	taken := map[int]bool{}
	for _, node := range seq.Content {
		at := node.Line - 1
		if node.Kind != yaml.ScalarNode || node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 || node.Alias != nil ||
			strings.Contains(node.Value, "\n") || at < 0 || at >= len(lines) || taken[at] ||
			!strings.HasPrefix(strings.TrimSpace(lines[at]), "-") {
			return nil, false
		}
		taken[at] = true
		items = append(items, ruleItem{line: at, raw: strings.TrimSpace(lines[at]), value: strings.TrimSpace(node.Value)})
	}
	// Whatever else is there must be blank or a comment; a rule continued on
	// a second line is neither.
	for i, line := range lines {
		if line = strings.TrimSpace(line); !taken[i] && line != "" && !strings.HasPrefix(line, "#") {
			return nil, false
		}
	}
	return items, true
}

// ruleFields splits a rule's value at its top-level commas: the payload of a
// logical rule keeps its own commas inside parentheses.
func ruleFields(value string) []string {
	var fields []string
	depth, start := 0, 0
	for i, r := range value {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth <= 0 {
				fields = append(fields, strings.TrimSpace(value[start:i]))
				start = i + 1
			}
		}
	}
	return append(fields, strings.TrimSpace(value[start:]))
}

// ownRuleTargets returns every field after the first of the block's rules: a
// superset of the groups they target, which is all its callers need (a group
// named here is not the release's to remove).
func ownRuleTargets(own string) map[string]bool {
	out := map[string]bool{}
	items, _ := ruleItems(own)
	for _, item := range items {
		for i, field := range ruleFields(item.value) {
			if i > 0 {
				out[field] = true
			}
		}
	}
	return out
}

func countRuleLines(body string) int {
	items, _ := ruleItems(body)
	return len(items)
}

//go:embed official_rules_withdrawn.txt
var withdrawnOfficialRulesText string

// withdrawnOfficialRules is the set of rules official releases once had and
// the embedded release no longer has. In edited rules such a line is an old
// official one, not the administrator's own.
var withdrawnOfficialRules = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(withdrawnOfficialRulesText, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			out[line] = true
		}
	}
	return out
})

var embeddedOfficialRuleValues = sync.OnceValue(func() map[string]bool {
	out := map[string]bool{}
	var doc officialRulesView
	if yaml.Unmarshal(EmbeddedOfficialRules(), &doc) == nil {
		items, _ := ruleItems(doc.Content)
		for _, item := range items {
			out[item.value] = true
		}
	}
	return out
})

// ownLines is what putting official rules back makes of edited rules.
type ownLines struct {
	text    string   // for the own-rules block: the kept lines, each with its comment
	kept    []string // the administrator's own lines, in their order
	dropped []string // own lines that cannot move to the top
	old     int      // lines of past official releases, which the release replaces
}

// ownLinesOf sorts the rules of an edited body that the release does not
// have. A line past releases had is an old official line and goes; with
// exact set, the body was edited from this very release, so no line of it can
// be a leftover and that test is not made. Anything else is the
// administrator's own and is kept, with the comment directly above it when
// that is not the release's; a catch-all among them is dropped, since above
// the official rules it would take every connection. ok is false when the
// body cannot be taken apart line by line.
func ownLinesOf(edited, release string, exact bool) (out ownLines, ok bool) {
	items, ok := ruleItems(edited)
	if !ok {
		return out, false
	}
	theirs, _ := ruleItems(release)
	left := map[string]int{}
	for _, item := range theirs {
		left[item.value]++
	}
	releaseComments := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(release, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "#") {
			releaseComments[line] = true
		}
	}
	if exact {
		// The stamp says the body was edited from this release. A body that
		// both lacks lines of the release and holds lines older releases
		// had says otherwise: it is an older release under a newer stamp (a
		// draft saved over an update), and its old lines are not own lines.
		seen, leftover := map[string]int{}, false
		for _, item := range items {
			seen[item.value]++
			leftover = leftover || (left[item.value] == 0 && withdrawnOfficialRules()[item.value])
		}
		if leftover {
			for value, n := range left {
				if seen[value] < n {
					exact = false
					break
				}
			}
		}
	}
	lines := strings.Split(strings.ReplaceAll(edited, "\r\n", "\n"), "\n")
	var b strings.Builder
	for _, item := range items {
		switch {
		case left[item.value] > 0:
			left[item.value]--
		case !exact && (embeddedOfficialRuleValues()[item.value] || withdrawnOfficialRules()[item.value]):
			out.old++
		case isCatchAllRule(item.value):
			out.dropped = append(out.dropped, item.raw)
		default:
			first := item.line
			for first > 0 {
				above := strings.TrimSpace(lines[first-1])
				if !strings.HasPrefix(above, "#") || releaseComments[above] ||
					strings.HasPrefix(above, ownRulesBeginPrefix) || strings.HasPrefix(above, ownRulesEndPrefix) {
					break
				}
				first--
			}
			for _, comment := range lines[first:item.line] {
				b.WriteString(strings.TrimSpace(comment) + "\n")
			}
			b.WriteString(item.raw + "\n")
			out.kept = append(out.kept, item.raw)
		}
	}
	out.text = b.String()
	return out, true
}

// isCatchAllRule reports whether a rule matches every connection, or every
// address of a family.
func isCatchAllRule(value string) bool {
	fields := ruleFields(value)
	switch strings.ToUpper(fields[0]) {
	case "MATCH", "FINAL":
		return true
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR":
		return len(fields) > 1 && strings.HasSuffix(fields[1], "/0")
	}
	return false
}

// withOwnLines returns the own-rules block with text added at its end,
// opening one when there is none.
func withOwnLines(own, text string) string {
	if text == "" {
		return own
	}
	if own == "" {
		return ownRulesBegin + "\n" + text + ownRulesEnd + "\n"
	}
	body := strings.TrimRight(own, "\r\n")
	at := strings.LastIndexByte(body, '\n') + 1 // the closing line
	return body[:at] + text + body[at:] + "\n"
}

// InstalledOfficialRules describes the installed default rule set.
type InstalledOfficialRules struct {
	// Official is true while the rules are an official release, unedited.
	Official bool
	// Serial is that release; 0 for a release from before stamps.
	Serial int
	// OwnRules counts the rule lines of the own-rules block above them.
	OwnRules int
}

// InspectOfficialRules reads which official release, if any, the installed
// default rule set is.
func InspectOfficialRules(configDir string) InstalledOfficialRules {
	installed, err := os.ReadFile(filepath.Join(configDir, officialRulesFile))
	if err != nil {
		return InstalledOfficialRules{}
	}
	var have officialRulesView
	if yaml.Unmarshal(installed, &have) != nil || have.MihomoRules != "" {
		return InstalledOfficialRules{}
	}
	own, official := splitOwnRules(have.Content)
	digest, n := officialContentSHA256(official), countRuleLines(own)
	switch {
	case have.Official != nil && have.Official.ContentSHA256 == digest:
		return InstalledOfficialRules{Official: true, Serial: have.Official.Serial, OwnRules: n}
	case digest == embeddedOfficialStamp().ContentSHA256:
		return InstalledOfficialRules{Official: true, Serial: embeddedOfficialStamp().Serial, OwnRules: n}
	case slices.Contains(historicalOfficialContentSHA256s, digest):
		return InstalledOfficialRules{Official: true, OwnRules: n}
	}
	return InstalledOfficialRules{}
}

// EmbeddedOfficialRules returns the release this build carries.
func EmbeddedOfficialRules() []byte {
	body, err := defaultsFS.ReadFile("files/" + officialRulesFile)
	if err != nil {
		panic("seed: embedded " + officialRulesFile + ": " + err.Error())
	}
	return body
}

// EmbeddedOfficialRulesSerial returns the serial of the release this build
// carries.
func EmbeddedOfficialRulesSerial() int { return embeddedOfficialStamp().Serial }

// embeddedOfficialStamp is the stamp of the release this build carries. A
// test holds the embedded file to a stamp that matches it, so this cannot
// fail in a build that passed.
var embeddedOfficialStamp = sync.OnceValue(func() officialRulesStamp {
	next, err := parseOfficialRelease(EmbeddedOfficialRules())
	if err != nil {
		panic("seed: embedded " + officialRulesFile + ": " + err.Error())
	}
	return *next.Official
})

// OfficialRulesSerial returns the serial a release file carries, after
// checking that its stamp matches its rules and its order.
func OfficialRulesSerial(release []byte) (int, error) {
	next, err := parseOfficialRelease(release)
	if err != nil {
		return 0, err
	}
	return next.Official.Serial, nil
}

func parseOfficialRelease(release []byte) (officialRulesView, error) {
	var next officialRulesView
	if err := yaml.Unmarshal(release, &next); err != nil {
		return next, fmt.Errorf("parse official rules: %w", err)
	}
	if next.Official == nil ||
		next.Official.ContentSHA256 != officialContentSHA256(next.Content) ||
		next.Official.OrderSHA256 != officialOrderSHA256(next.ProxyGroupOrder) {
		return next, fmt.Errorf("official rules carry no stamp that matches them")
	}
	return next, nil
}

// upgradeOfficialRulesTo is ApplyOfficialRules for the start of the panel:
// whatever keeps the rules as they are is logged, never returned.
func upgradeOfficialRulesTo(configDir string, release []byte) error {
	result, err := ApplyOfficialRules(configDir, release, false)
	if err != nil {
		return err
	}
	if result.Detail != "" {
		skipOfficialRules("%s", result.Detail)
	}
	return nil
}

// ApplyOfficialRules takes a release into the installed default rule set when
// its rules are still an official release older than this one. With dryRun it
// reports what would happen and writes nothing.
//
// The error is about the release (it does not parse, or does not match its
// own stamp) or about reading the installed file at all. Everything that is a
// state of the installation is an outcome.
func ApplyOfficialRules(configDir string, release []byte, dryRun bool) (OfficialRulesResult, error) {
	return ApplyOfficialRulesWith(configDir, release, OfficialRulesOptions{DryRun: dryRun})
}

// ReplaceWithOfficialRules is ApplyOfficialRules for an administrator who
// asked for edited rules to be put back to the official ones: an edited rule
// body is replaced too, and the result lists the lines that go with it.
// Everything else of the rule set is kept, as in an update, and the same
// refusals apply (members kept for a group that would no longer exist).
//
// A rule set with Mihomo sub-rules or rematch outbounds is refused: those
// belong with rules of its own, and replacing the rules under them would
// leave them pointing at nothing.
func ReplaceWithOfficialRules(configDir string, release []byte, dryRun bool) (OfficialRulesResult, error) {
	return ApplyOfficialRulesWith(configDir, release, OfficialRulesOptions{DryRun: dryRun, ReplaceEdited: true})
}

// ApplyOfficialRulesWith is ApplyOfficialRules with every choice spelled out.
func ApplyOfficialRulesWith(configDir string, release []byte, opts OfficialRulesOptions) (OfficialRulesResult, error) {
	dryRun, replaceEdited := opts.DryRun, opts.ReplaceEdited
	next, err := parseOfficialRelease(release)
	if err != nil {
		return OfficialRulesResult{}, err
	}
	result := OfficialRulesResult{To: next.Official.Serial}

	target := filepath.Join(configDir, officialRulesFile)
	installed, err := os.ReadFile(target)
	if err != nil {
		return result, fmt.Errorf("read managed default %s: %w", officialRulesFile, err)
	}
	installedSum := sha256.Sum256(installed)
	result.InstalledSHA256 = hex.EncodeToString(installedSum[:])
	if opts.ExpectSHA256 != "" && opts.ExpectSHA256 != result.InstalledSHA256 {
		result.Outcome = OfficialRulesBlocked
		result.Detail = "the rule set changed since it was previewed"
		return result, nil
	}
	if bytes.Equal(installed, release) {
		result.Outcome, result.From = OfficialRulesCurrent, next.Official.Serial
		return result, nil
	}
	var root yaml.Node
	var have officialRulesView
	if yaml.Unmarshal(installed, &root) != nil || yaml.Unmarshal(installed, &have) != nil ||
		len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode || have.MihomoRules != "" {
		// Not a document this upgrade understands: leave it alone.
		result.Outcome = OfficialRulesUnreadable
		return result, nil
	}
	doc := root.Content[0]

	// Which release, if any, are the installed rules?
	// The own-rules block is the administrator's; the release is compared
	// with, and replaces, the body below it.
	own, installedRules := splitOwnRules(have.Content)
	contentDigest := officialContentSHA256(installedRules)
	stamped := have.Official != nil && have.Official.ContentSHA256 == contentDigest
	if stamped {
		result.From = have.Official.Serial
	}
	switch {
	case stamped && have.Official.Serial > next.Official.Serial:
		result.Outcome = OfficialRulesNewer
		return result, nil
	case stamped && have.Official.Serial == next.Official.Serial:
		result.Outcome = OfficialRulesCurrent
		if contentDigest != next.Official.ContentSHA256 {
			// Two bodies under one serial: a release that forgot to raise
			// it. Not for this code to settle.
			result.Detail = fmt.Sprintf("its rules carry serial %d with a different body than the release offered", next.Official.Serial)
		}
		return result, nil
	case stamped:
		// An older release, named by its stamp.
	case contentDigest == next.Official.ContentSHA256:
		// This release, saved by a build that did not keep the stamp.
		result.From = next.Official.Serial
	case contentDigest == embeddedOfficialStamp().ContentSHA256:
		// This build's own release under a stamp that is not its own: a
		// draft from before an update, saved over it. The build knows its
		// rules whatever stamp sits beside them.
		result.From = embeddedOfficialStamp().Serial
	case slices.Contains(historicalOfficialContentSHA256s, contentDigest):
		// A release from before stamps.
	case !replaceEdited:
		result.Outcome = OfficialRulesEdited // edited rules belong to the administrator
		return result, nil
	case have.ownsGroups():
		result.Outcome = OfficialRulesBlocked
		result.Detail = "it has Mihomo sub-rules or rematch outbounds, which belong with rules of its own"
		return result, nil
	case have.Official != nil && have.Official.Serial > next.Official.Serial:
		// Which of its lines are official is known only up to the release
		// offered; the newer one's would all pass for the administrator's.
		result.Outcome = OfficialRulesBlocked
		result.Detail = fmt.Sprintf("its rules were edited from release %d, newer than release %d offered here", have.Official.Serial, next.Official.Serial)
		return result, nil
	default:
		result.ReplacesEdited = true
	}

	// Members and options kept for a group the release no longer has would be
	// dropped silently by the next save from the panel. Stop instead. A file
	// with sub-rules or rematch outbounds may define groups of its own; those
	// it lists in its order are its own and stay.
	var sorted ownLines
	if result.ReplacesEdited {
		// The administrator's own lines go on being matched first, from the
		// block.
		var ok bool
		// The panel carries the stamp through a save, so edited rules can
		// still name the release they were edited from.
		exact := have.Official != nil && have.Official.ContentSHA256 == next.Official.ContentSHA256
		if sorted, ok = ownLinesOf(installedRules, next.Content, exact); !ok {
			result.Outcome = OfficialRulesBlocked
			result.Detail = "its rules are not written one to a line, so the lines of your own cannot be told apart and kept"
			return result, nil
		}
		own = withOwnLines(own, sorted.text)
		result.KeptRules = len(sorted.kept)
		result.KeptRuleLines = sorted.kept[:min(len(sorted.kept), maxKeptRuleLines)]
		result.RemovedRuleLines = sorted.dropped[:min(len(sorted.dropped), maxKeptRuleLines)]
	}
	if own != "" {
		// The block and the release must read as one list, the block's rules
		// and then the release's: a block indented unlike the release, or
		// with a rule over several lines, would not.
		mine, okMine := ruleItems(own)
		theirs, okTheirs := ruleItems(next.Content)
		joined, okJoined := ruleItems(strings.TrimRight(own, "\r\n") + "\n" + next.Content)
		if !okMine || !okTheirs || !okJoined || len(joined) != len(mine)+len(theirs) {
			result.Outcome = OfficialRulesBlocked
			result.Detail = "its own-rules block and the official rules do not read as one list (check the block's indentation, one rule to a line)"
			return result, nil
		}
	}
	ownTargets := ownRuleTargets(own)
	known := slices.Clone(next.ProxyGroupOrder)
	if have.ownsGroups() {
		known = append(known, have.ProxyGroupOrder...)
	}
	for group := range ownTargets {
		known = append(known, group)
	}
	for _, settings := range []map[string]yaml.Node{have.ProxyGroupMembers, have.ProxyGroupOptions} {
		for group := range settings {
			if !slices.Contains(known, group) {
				result.Outcome = OfficialRulesBlocked
				result.Detail = fmt.Sprintf("it keeps members or options for %q, a group the new official rules do not have", group)
				return result, nil
			}
		}
	}

	order := mergeOfficialOrder(have, next.ProxyGroupOrder, stamped, ownTargets)
	result.AddedRules, result.RemovedRules = diffRuleLines(installedRules, next.Content)
	if result.ReplacesEdited {
		// Kept lines moved; what left is old official lines and catch-alls.
		result.RemovedRules = sorted.old + len(sorted.dropped)
	}
	for _, group := range order {
		if !slices.Contains(have.ProxyGroupOrder, group) {
			result.AddedGroups = append(result.AddedGroups, group)
		}
	}
	for _, group := range have.ProxyGroupOrder {
		if !slices.Contains(order, group) {
			result.RemovedGroups = append(result.RemovedGroups, group)
		}
	}
	blocked := func(err error) (OfficialRulesResult, error) {
		result.Outcome, result.Detail = OfficialRulesBlocked, err.Error()
		return result, nil
	}
	body, err := rewriteOfficialRules(installed, release, &root, doc, have, next, order, own)
	if err != nil {
		return blocked(err)
	}
	if opts.Check != nil {
		if err := opts.Check(installed, body); err != nil {
			return blocked(err)
		}
	}
	result.Outcome = OfficialRulesUpdate
	if dryRun {
		return result, nil
	}
	// Rename into place: a crash must not leave half a rule set behind.
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return blocked(err)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return blocked(err)
	}
	result.Written = true
	return result, nil
}

// diffRuleLines counts the rule lines only the new body has and those only
// the old body has. Comments and blank lines are not rules.
func diffRuleLines(old, new string) (added, removed int) {
	lines := func(body string) map[string]int {
		out := map[string]int{}
		for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
			if line = strings.TrimSpace(line); strings.HasPrefix(line, "- ") {
				out[line]++
			}
		}
		return out
	}
	was, is := lines(old), lines(new)
	for line, n := range is {
		if n > was[line] {
			added += n - was[line]
		}
	}
	for line, n := range was {
		if n > is[line] {
			removed += n - is[line]
		}
	}
	return added, removed
}

func skipOfficialRules(format string, args ...any) {
	applog.Warn("seed: " + officialRulesFile + " was not upgraded to the new official rules: " + fmt.Sprintf(format, args...))
}

// rewriteOfficialRules returns the file to write: the release itself when the
// installed file holds nothing of its own, otherwise the installed document
// with the rules, the order and the stamp replaced.
func rewriteOfficialRules(installed, release []byte, root, doc *yaml.Node, have, next officialRulesView, order []string, own string) ([]byte, error) {
	if own != "" && !strings.HasSuffix(own, "\n") {
		own += "\n"
	}
	content := own + next.Content
	if own == "" && slices.Equal(order, next.ProxyGroupOrder) && sameLocalFields(installed, release) {
		// Byte-identical to the release: its comments and layout are kept, as
		// the whole-file upgrade always did for an untouched installation.
		return release, nil
	}
	if !slices.Equal(order, have.ProxyGroupOrder) {
		setMappingValue(doc, "proxy_group_order", stringSequenceNode(order))
	}
	var stamp yaml.Node
	if err := stamp.Encode(next.Official); err != nil {
		return nil, fmt.Errorf("encode official stamp: %w", err)
	}
	setMappingValue(doc, "official", &stamp)

	// The rules go last as a literal block written here: the encoder would put
	// all of them on one double-quoted line, which nobody can read or edit.
	removeMappingKey(doc, "content")
	for _, literal := range []bool{true, false} {
		var out bytes.Buffer
		enc := yaml.NewEncoder(&out)
		enc.SetIndent(2)
		if !literal {
			setMappingValue(doc, "content", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: content})
		}
		if err := enc.Encode(root); err != nil {
			return nil, fmt.Errorf("encode: %w", err)
		}
		if err := enc.Close(); err != nil {
			return nil, fmt.Errorf("encode: %w", err)
		}
		if literal {
			block, ok := literalBlock("content", content)
			if !ok {
				continue
			}
			out.WriteString(block)
		}
		// Never write a file that does not read back as the release it claims.
		var check officialRulesView
		if yaml.Unmarshal(out.Bytes(), &check) != nil {
			continue
		}
		checkOwn, checkRules := splitOwnRules(check.Content)
		if checkOwn == own &&
			officialContentSHA256(checkRules) == next.Official.ContentSHA256 &&
			check.Official != nil && *check.Official == *next.Official &&
			slices.Equal(check.ProxyGroupOrder, order) {
			return out.Bytes(), nil
		}
	}
	return nil, fmt.Errorf("the rewritten file does not read back as serial %d", next.Official.Serial)
}

// sameLocalFields reports whether two rule set files agree on everything that
// is neither the rules, the order nor the stamp.
func sameLocalFields(a, b []byte) bool {
	var x, y map[string]any
	if yaml.Unmarshal(a, &x) != nil || yaml.Unmarshal(b, &y) != nil {
		return false
	}
	for _, key := range []string{"content", "proxy_group_order", "official"} {
		delete(x, key)
		delete(y, key)
	}
	return reflect.DeepEqual(x, y)
}

// literalBlock renders `key: |` followed by text as a YAML literal block at the
// top level of a document. It declines text a literal block cannot carry
// unchanged; the caller reads the result back in any case.
func literalBlock(key, text string) (string, bool) {
	if text == "" || !strings.HasSuffix(text, "\n") || strings.HasSuffix(text, "\n\n") ||
		strings.ContainsAny(text, "\r\t") || strings.HasPrefix(text, " ") || strings.HasPrefix(text, "\n") {
		return "", false
	}
	var b strings.Builder
	b.WriteString(key + ": |\n")
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line != "" {
			b.WriteString("  " + line)
		}
		b.WriteString("\n")
	}
	return b.String(), true
}

// mergeOfficialOrder returns the proxy_group_order after taking a release. An
// order that is still an official one becomes the release's order. An order
// the administrator arranged is kept: groups the release no longer has leave
// it, and each group the release adds goes right after the group it follows in
// the release's order. A file with sub-rules or rematch outbounds may list
// groups of its own, so nothing is taken out of its order.
func mergeOfficialOrder(have officialRulesView, release []string, stamped bool, ownTargets map[string]bool) []string {
	digest := officialOrderSHA256(have.ProxyGroupOrder)
	untouched := slices.Contains(historicalOfficialOrderSHA256s, digest)
	if stamped && have.Official.OrderSHA256 == digest {
		untouched = true
	}
	if len(have.ProxyGroupOrder) == 0 {
		return slices.Clone(release)
	}
	if untouched {
		// The release's order, and after it the groups only the own-rules
		// block targets: they are not the release's to drop.
		order := slices.Clone(release)
		for _, group := range have.ProxyGroupOrder {
			if ownTargets[group] && !slices.Contains(order, group) {
				order = append(order, group)
			}
		}
		return order
	}
	var order []string
	for _, group := range have.ProxyGroupOrder {
		if (slices.Contains(release, group) || have.ownsGroups() || ownTargets[group]) && !slices.Contains(order, group) {
			order = append(order, group)
		}
	}
	for i, group := range release {
		if slices.Contains(order, group) {
			continue
		}
		at := 0
		if i > 0 {
			at = slices.Index(order, release[i-1]) + 1
		}
		order = slices.Insert(order, at, group)
	}
	return order
}

// setMappingValue replaces the value of key in a mapping node, or adds the key
// ahead of `content` (the rules are long; everything else reads better above
// them) when the mapping does not have it.
func setMappingValue(mapping *yaml.Node, key string, value *yaml.Node) {
	at := len(mapping.Content)
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		switch mapping.Content[i].Value {
		case key:
			mapping.Content[i+1] = value
			return
		case "content":
			at = i
		}
	}
	name := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}
	mapping.Content = slices.Insert(mapping.Content, at, name, value)
}

func removeMappingKey(mapping *yaml.Node, key string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content = slices.Delete(mapping.Content, i, i+2)
			return
		}
	}
}

func stringSequenceNode(values []string) *yaml.Node {
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, v := range values {
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: v})
	}
	return seq
}
