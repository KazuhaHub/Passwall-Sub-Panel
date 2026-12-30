package seed

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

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

func upgradeOfficialRulesTo(configDir string, release []byte) error {
	var next officialRulesView
	if err := yaml.Unmarshal(release, &next); err != nil {
		return fmt.Errorf("parse official rules: %w", err)
	}
	if next.Official == nil ||
		next.Official.ContentSHA256 != officialContentSHA256(next.Content) ||
		next.Official.OrderSHA256 != officialOrderSHA256(next.ProxyGroupOrder) {
		return fmt.Errorf("official rules carry no stamp that matches them")
	}

	target := filepath.Join(configDir, officialRulesFile)
	installed, err := os.ReadFile(target)
	if err != nil {
		return fmt.Errorf("read managed default %s: %w", officialRulesFile, err)
	}
	if bytes.Equal(installed, release) {
		return nil
	}
	var root yaml.Node
	var have officialRulesView
	if yaml.Unmarshal(installed, &root) != nil || yaml.Unmarshal(installed, &have) != nil {
		return nil // not a document this upgrade understands: leave it alone
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode || have.MihomoRules != "" {
		return nil
	}
	doc := root.Content[0]

	// Which release, if any, are the installed rules?
	contentDigest := officialContentSHA256(have.Content)
	stamped := have.Official != nil && have.Official.ContentSHA256 == contentDigest
	switch {
	case stamped && have.Official.Serial > next.Official.Serial:
		return nil // newer than this build's release
	case stamped && have.Official.Serial == next.Official.Serial:
		if contentDigest != next.Official.ContentSHA256 {
			// Two bodies under one serial: a release that forgot to raise
			// it. Not for this code to settle.
			skipOfficialRules("its rules carry serial %d with a different body than this build's", next.Official.Serial)
		}
		return nil // this release already
	case stamped:
		// An older release, named by its stamp.
	case contentDigest == next.Official.ContentSHA256:
		// This release, saved by a build that did not keep the stamp.
	case slices.Contains(historicalOfficialContentSHA256s, contentDigest):
		// A release from before stamps.
	default:
		return nil // edited rules belong to the administrator
	}

	// Members and options kept for a group the release no longer has would be
	// dropped silently by the next save from the panel. Stop instead. A file
	// with sub-rules or rematch outbounds may define groups of its own; those
	// it lists in its order are its own and stay.
	known := slices.Clone(next.ProxyGroupOrder)
	if have.ownsGroups() {
		known = append(known, have.ProxyGroupOrder...)
	}
	for _, settings := range []map[string]yaml.Node{have.ProxyGroupMembers, have.ProxyGroupOptions} {
		for group := range settings {
			if !slices.Contains(known, group) {
				skipOfficialRules("it keeps members or options for %q, a group the new official rules do not have", group)
				return nil
			}
		}
	}

	order := mergeOfficialOrder(have, next.ProxyGroupOrder, stamped)
	body, err := rewriteOfficialRules(installed, release, &root, doc, have, next, order)
	if err != nil {
		skipOfficialRules("%v", err)
		return nil
	}
	// Rename into place: a crash must not leave half a rule set behind.
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		skipOfficialRules("%v", err)
		return nil
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		skipOfficialRules("%v", err)
		return nil
	}
	return nil
}

func skipOfficialRules(format string, args ...any) {
	applog.Warn("seed: " + officialRulesFile + " was not upgraded to the new official rules: " + fmt.Sprintf(format, args...))
}

// rewriteOfficialRules returns the file to write: the release itself when the
// installed file holds nothing of its own, otherwise the installed document
// with the rules, the order and the stamp replaced.
func rewriteOfficialRules(installed, release []byte, root, doc *yaml.Node, have, next officialRulesView, order []string) ([]byte, error) {
	if slices.Equal(order, next.ProxyGroupOrder) && sameLocalFields(installed, release) {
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
			setMappingValue(doc, "content", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: next.Content})
		}
		if err := enc.Encode(root); err != nil {
			return nil, fmt.Errorf("encode: %w", err)
		}
		if err := enc.Close(); err != nil {
			return nil, fmt.Errorf("encode: %w", err)
		}
		if literal {
			block, ok := literalBlock("content", next.Content)
			if !ok {
				continue
			}
			out.WriteString(block)
		}
		// Never write a file that does not read back as the release it claims.
		var check officialRulesView
		if err := yaml.Unmarshal(out.Bytes(), &check); err == nil &&
			officialContentSHA256(check.Content) == next.Official.ContentSHA256 &&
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
func mergeOfficialOrder(have officialRulesView, release []string, stamped bool) []string {
	digest := officialOrderSHA256(have.ProxyGroupOrder)
	untouched := slices.Contains(historicalOfficialOrderSHA256s, digest)
	if stamped && have.Official.OrderSHA256 == digest {
		untouched = true
	}
	if untouched || len(have.ProxyGroupOrder) == 0 {
		return slices.Clone(release)
	}
	var order []string
	for _, group := range have.ProxyGroupOrder {
		if (slices.Contains(release, group) || have.ownsGroups()) && !slices.Contains(order, group) {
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
