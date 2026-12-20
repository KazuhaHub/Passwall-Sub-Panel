package render

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

type subscriptionLineName struct {
	nodeID int64
	lineID string
	// family is the IP family spelling of a direct entry ("", "4" or "6",
	// ADR 0045). It is not part of the line's identity (lineID stays "direct"
	// for both variants); it keeps the two entries of one line apart in the
	// catalog's token, allocation order and short identity.
	family string
	// plain is the node's name without the " IPv4" / " IPv6" suffix, set only
	// when both families of a node are published. Only the IPv4 variant
	// registers it, so a rule naming the node keeps resolving (to the IPv4
	// entry, the one listed first) after a user switches to `both`: the
	// preference is self-service, and refusing the name as ambiguous would let
	// a user break their own subscription over a rule the administrator wrote.
	plain string
	base  string
	kind  string
	token string
}

// variantID is lineID plus the family spelling, the unit that is unique per
// rendered entry.
func (line subscriptionLineName) variantID() string {
	if line.family != "" {
		return line.lineID + "@" + line.family
	}
	return line.lineID
}

// A catalog is request-local. Public names are aliases, never identities.
// URI and admin candidate catalogs keep the original renderItem.name values.
type lineNameCatalog struct {
	lines   map[string]subscriptionLineName
	aliases map[string][]string
	probe   string
	origin  string
}

func newLineNameCatalog(items []renderItem, flags bool, nodes ...[]*domain.Node) (*lineNameCatalog, []renderItem) {
	catalog := &lineNameCatalog{lines: map[string]subscriptionLineName{}, aliases: map[string][]string{}}
	internal := append([]renderItem(nil), items...)
	// Lines that have a live entry, by identity: a family variant's token
	// differs from the direct definition's, so the tombstone below must not be
	// registered next to it (it would share the node's name and make a plain
	// reference ambiguous).
	type liveLine struct {
		node int64
		line string
	}
	live := map[liveLine]bool{}
	prefix := "psp-line-" + uuid.NewString() + "-"
	catalog.probe = prefix + "probe"
	for i, item := range items {
		if item.node == nil || item.isSeparator {
			continue
		}
		token := fmt.Sprintf("%s%d:%s", prefix, item.node.ID, item.variantID())
		line := subscriptionLineName{nodeID: item.node.ID, lineID: item.lineID(), base: item.name, kind: subscriptionLineKind(item), token: token}
		// Only a variant published beside its sibling is a separate name; a
		// single-family entry keeps the direct line's identity (variantID).
		if item.familySuffix != "" {
			line.family = item.family
			if item.family == domain.FamilyV4 {
				line.plain = strings.TrimSuffix(item.name, item.familySuffix)
			}
		}
		catalog.add(line)
		internal[i].name = token
		live[liveLine{item.node.ID, item.lineID()}] = true
	}
	// Register current but unavailable definitions as tombstone aliases. An
	// explicit reference to a stopped/deleted line must never select a sibling.
	if len(nodes) > 0 {
		for _, node := range nodes[0] {
			if node == nil || node.IsSeparator() {
				continue
			}
			definitions := []renderItem{{node: node, name: node.DisplayName}}
			for i := range node.Relays {
				definitions = append(definitions, renderItem{node: node, relay: &node.Relays[i], name: relayEntryName(node.DisplayName, node.Relays[i])})
			}
			// The unavailable-line aliases resolve "{{ factor }}" exactly as
			// the live items already did.
			applyFactorPlaceholder(definitions)
			if flags {
				applyRegionFlagPrefix(definitions)
			}
			for _, definition := range definitions {
				token := fmt.Sprintf("%s%d:%s", prefix, node.ID, definition.lineID())
				if _, exists := catalog.lines[token]; !exists && !live[liveLine{node.ID, definition.lineID()}] {
					catalog.add(subscriptionLineName{nodeID: node.ID, lineID: definition.lineID(), base: definition.name, kind: subscriptionLineKind(definition), token: token})
				}
			}
		}
	}
	return catalog, internal
}

// Labels are independent of the administrator's UI language, like the base
// proxy names. Never infer a line's kind from its display name or UUID.
func subscriptionLineKind(item renderItem) string {
	if item.relay != nil {
		return "中转"
	}
	return "直连"
}

func (line subscriptionLineName) typedName() string {
	return fmt.Sprintf("%s [%s]", line.base, line.kind)
}

func (line subscriptionLineName) shortIdentity() string {
	if line.lineID == "direct" {
		if line.family != "" {
			return fmt.Sprintf("%d@%s", line.nodeID, line.family)
		}
		return fmt.Sprint(line.nodeID)
	}
	return line.lineID
}

func (line subscriptionLineName) shortName(length int) string {
	id := line.shortIdentity()
	return fmt.Sprintf("%s [%s:%s]", line.base, line.kind, id[:min(length, len(id))])
}

// aliasForms are every spelling a reference to this line may use: its name,
// the explicit "[node:line]" and typed forms, and the public names allocation
// can produce.
func (line subscriptionLineName) aliasForms() []string {
	aliases := []string{line.base, fmt.Sprintf("%s [%d:%s]", line.base, line.nodeID, line.variantID()), line.typedName()}
	// Reconstruct new public names as aliases too, even when the current final
	// set no longer needs a suffix. Ambiguous aliases still fail closed.
	id := line.shortIdentity()
	for length := min(8, len(id)); length <= len(id); length++ {
		aliases = append(aliases, line.shortName(length))
	}
	return append(aliases, fmt.Sprintf("%s [%s:%s:%d]", line.base, line.kind, id, line.nodeID))
}

func (c *lineNameCatalog) add(line subscriptionLineName) {
	c.lines[line.token] = line
	aliases := line.aliasForms()
	if line.plain != "" {
		// The IPv4 entry of a split node also answers to every form the
		// unsplit direct entry did ("Tokyo", "Tokyo [12:direct]",
		// "Tokyo [直连:12]"), so references written before the user chose
		// `both` keep resolving.
		before := subscriptionLineName{nodeID: line.nodeID, lineID: line.lineID, base: line.plain, kind: line.kind}
		aliases = append(aliases, before.aliasForms()...)
	}
	for _, alias := range aliases {
		found := false
		for _, existing := range c.aliases[alias] {
			found = found || existing == line.token
		}
		if !found {
			c.aliases[alias] = append(c.aliases[alias], line.token)
		}
	}
}

func (c *lineNameCatalog) resolve(name string, fixed, available map[string]bool) (string, error) {
	if fixed[name] {
		return name, nil
	}
	if _, internal := c.lines[name]; internal {
		if !available[name] {
			return "", &lineRefError{code: RuleErrLineUnavailable, msg: fmt.Sprintf("unavailable subscription line %q", c.lines[name].base)}
		}
		return name, nil
	}
	aliases := c.aliases[name]
	if len(aliases) > 1 {
		identities := make([]string, 0, len(aliases))
		for _, token := range aliases {
			line := c.lines[token]
			identities = append(identities, fmt.Sprintf("%d:%s", line.nodeID, line.variantID()))
		}
		sort.Strings(identities)
		return "", &lineRefError{code: RuleErrLineDuplicate, msg: fmt.Sprintf("ambiguous subscription line %q (%s); use an explicit line reference", name, strings.Join(identities, ", "))}
	}
	if len(aliases) == 1 {
		if !available[aliases[0]] {
			return "", &lineRefError{code: RuleErrLineUnavailable, msg: fmt.Sprintf("unavailable subscription line %q", name)}
		}
		return aliases[0], nil
	}
	return name, nil
}

func (c *lineNameCatalog) allocate(kept, fixed map[string]bool) map[string]string {
	counts := map[string]int{}
	lines := []subscriptionLineName{}
	for token, line := range c.lines {
		if kept[token] {
			counts[line.base]++
			lines = append(lines, line)
		}
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].nodeID != lines[j].nodeID {
			return lines[i].nodeID < lines[j].nodeID
		}
		if lines[i].lineID != lines[j].lineID {
			return lines[i].lineID < lines[j].lineID
		}
		return lines[i].family < lines[j].family
	})
	reserved := map[string]bool{}
	for name := range fixed {
		reserved[name] = true
	}
	result := map[string]string{}
	// Reserve all genuinely unique base labels before allocating any suffixes.
	for _, line := range lines {
		if counts[line.base] == 1 && !fixed[line.base] {
			result[line.token] = line.base
			reserved[line.base] = true
		}
	}
	typedCounts := map[string]int{}
	for _, line := range lines {
		if _, assigned := result[line.token]; !assigned {
			typedCounts[line.typedName()]++
		}
	}
	// Reserve unique type labels before allocating any short identities, so a
	// generated suffix cannot displace another line's simpler valid name.
	pending := []subscriptionLineName{}
	lengths := map[string]int{}
	for _, line := range lines {
		if _, assigned := result[line.token]; assigned {
			continue
		}
		name := line.typedName()
		if typedCounts[name] == 1 && !reserved[name] {
			result[line.token], reserved[name] = name, true
		} else {
			pending = append(pending, line)
			lengths[line.token] = min(8, len(line.shortIdentity()))
		}
	}
	exhausted := []subscriptionLineName{}
	for len(pending) > 0 {
		counts := map[string]int{}
		for _, line := range pending {
			counts[line.shortName(lengths[line.token])]++
		}
		next := []subscriptionLineName{}
		for _, line := range pending {
			name := line.shortName(lengths[line.token])
			if counts[name] == 1 && !reserved[name] {
				result[line.token], reserved[name] = name, true
			} else if lengths[line.token] < len(line.shortIdentity()) {
				lengths[line.token]++
				next = append(next, line)
			} else {
				exhausted = append(exhausted, line)
			}
		}
		pending = next
	}
	// Identical full line IDs across nodes (or literal user-entered suffixes)
	// still cannot collide. Node identity and a final counter are rare fallbacks.
	for _, line := range exhausted {
		base := line.shortName(len(line.shortIdentity()))
		if line.lineID != "direct" {
			base = fmt.Sprintf("%s [%s:%s:%d]", line.base, line.kind, line.lineID, line.nodeID)
		}
		name := base
		for index := 2; reserved[name]; index++ {
			name = fmt.Sprintf("%s [%d]", base, index)
		}
		result[line.token], reserved[name] = name, true
	}
	return result
}

func configuredGroupNames(members map[string][]domain.ProxyGroupMember, options map[string]domain.ProxyGroupOptions) map[string]bool {
	fixed := map[string]bool{"🚀 节点选择": true, "🎮 UDP控制": true}
	for name, groupMembers := range members {
		fixed[name] = true
		for _, member := range groupMembers {
			if member.Kind == "proxy_group" {
				fixed[member.Value] = true
			}
		}
	}
	for name := range options {
		fixed[name] = true
	}
	return fixed
}

// Only the outbound target is rewritten. Preserve all condition text and flags,
// including nested logical expressions, quoting and no-resolve/src suffixes.
func rewriteRuleTarget(line string, transform func(string) (string, error), rawPolicy ...bool) (string, error) {
	// One split and one span scan serve every reading below. This runs for each
	// of ~9.5k rules in three passes of a full render, and reading the target
	// through mihomoRuleTarget split and scanned the line twice more.
	fields := splitRuleFields(line)
	target := ruleOutboundTarget(fields)
	spans := ruleFieldSpans(line)
	if len(rawPolicy) > 0 && rawPolicy[0] {
		target = ""
		if index := ruleOutboundTargetIndex(fields); index >= 0 && index < len(spans) {
			target = strings.TrimSpace(line[spans[index][0]:spans[index][1]])
		}
	}
	if target == "" {
		return line, nil
	}
	replacement, err := transform(target)
	if err == nil && len(rawPolicy) > 0 && rawPolicy[0] && strings.ContainsAny(replacement, ",\r\n") {
		return "", fmt.Errorf("mihomo rule target %q cannot contain a comma or newline; reference this line through a proxy group", replacement)
	}
	if err != nil || replacement == target {
		return line, err
	}
	if index := ruleOutboundTargetIndex(fields); index >= 0 && index < len(spans) {
		span := spans[index]
		part := line[span[0]:span[1]]
		trimmed := strings.TrimSpace(part)
		begin := span[0] + strings.Index(part, trimmed)
		end := begin + len(trimmed)
		if len(rawPolicy) > 0 && rawPolicy[0] {
			return line[:begin] + replacement + line[end:], nil
		}
		var encoded strings.Builder
		writer := csv.NewWriter(&encoded)
		if err := writer.Write([]string{replacement}); err != nil {
			return "", err
		}
		writer.Flush()
		return line[:begin] + strings.TrimSuffix(encoded.String(), "\n") + line[end:], writer.Error()
	}
	return "", fmt.Errorf("cannot locate subscription rule target %q", target)
}

func mihomoRuleTarget(line string) string {
	fields := splitRuleFields(line)
	spans := ruleFieldSpans(line)
	if index := ruleOutboundTargetIndex(fields); index >= 0 && index < len(spans) {
		return strings.TrimSpace(line[spans[index][0]:spans[index][1]])
	}
	return ""
}

func ruleFieldSpans(line string) [][2]int {
	start, depth := 0, 0
	var quote byte
	// Nearly every rule has three or four fields.
	spans := make([][2]int, 0, 4)
	for index := 0; index < len(line); index++ {
		ch := line[index]
		if quote != 0 {
			if ch == '\\' && index+1 < len(line) {
				index++
			} else if ch == quote {
				if index+1 < len(line) && line[index+1] == quote {
					index++
				} else {
					quote = 0
				}
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				spans = append(spans, [2]int{start, index})
				start = index + 1
			}
		}
	}
	return append(spans, [2]int{start, len(line)})
}

// Stable codes of a RuleTextError. The page maps them to its own wording; the
// message is only the server's English text for logs and API readers.
const (
	RuleErrYAML            = "yaml"             // the text is not valid YAML
	RuleErrNotString       = "not_string"       // a YAML list item that is not a string
	RuleErrLineUnavailable = "line_unavailable" // names a subscription line that is stopped or deleted
	RuleErrLineDuplicate   = "line_duplicate"   // names a line that more than one entry answers to
	RuleErrTarget          = "target_invalid"   // the target cannot be written into a rule
	RuleErrOther           = "rule"
)

// lineRefError is a resolve failure that knows its code, so prepareRules can
// report it without parsing the message.
type lineRefError struct{ code, msg string }

func (e *lineRefError) Error() string { return e.msg }

// RuleTextError is a rule text that cannot be prepared, with where in the text.
// Error() is exactly the message prepareRules always returned, so what site
// rules (and every errors.Is / log reader) see is unchanged; Code and Line are
// for the personal-rules check. Line is 1-based in the text prepareRules was
// given, 0 when unknown.
type RuleTextError struct {
	Code string
	Line int
	// Personal is set for the user's own text; Line is then corrected for the
	// rules the render prepends (see previewContext.personalOffset).
	Personal bool
	err      error
}

func (e *RuleTextError) Error() string { return e.err.Error() }
func (e *RuleTextError) Unwrap() error { return e.err }

var yamlLineRE = regexp.MustCompile(`line (\d+)`)

func ruleTextError(code string, line int, err error) *RuleTextError {
	var ref *lineRefError
	if errors.As(err, &ref) {
		code = ref.code
	} else if code == RuleErrOther && strings.Contains(err.Error(), "cannot contain a comma or newline") {
		code = RuleErrTarget
	}
	return &RuleTextError{Code: code, Line: line, err: err}
}

// preparePersonalRules is prepareRules for the user's own text: the same work,
// with a failure marked so its line number can be corrected for the node
// rules rendered in front of it. When deg is armed (a subscription render, see
// personalDegradation) a rule that cannot be prepared is dropped, as if it had
// never been written, instead of failing the render.
func (c *lineNameCatalog) preparePersonalRules(content string, fixed, available map[string]bool, deg *personalDegradation, rawPolicy ...bool) (string, error) {
	var drop func(*RuleTextError) bool
	if deg.armed() {
		drop = deg.drop
	}
	out, err := c.prepareRulesDropping(content, fixed, available, drop, rawPolicy...)
	var te *RuleTextError
	if errors.As(err, &te) {
		te.Personal = true
	}
	return out, err
}

func (c *lineNameCatalog) prepareRules(content string, fixed, available map[string]bool, rawPolicy ...bool) (string, error) {
	return c.prepareRulesDropping(content, fixed, available, nil, rawPolicy...)
}

// prepareRulesDropping is prepareRules with an optional way out for a rule that
// fails while being prepared: drop is told about the failure and, when it
// returns true, that one rule is left out (a list item removed, or a text line
// blanked) and the rest go on. Failures with no rule to point at (the text is
// not YAML) are always returned.
func (c *lineNameCatalog) prepareRulesDropping(content string, fixed, available map[string]bool, drop func(*RuleTextError) bool, rawPolicy ...bool) (string, error) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(content), &document); err != nil {
		line := 0
		if m := yamlLineRE.FindStringSubmatch(err.Error()); m != nil {
			line, _ = strconv.Atoi(m[1])
		}
		return "", ruleTextError(RuleErrYAML, line, fmt.Errorf("parse subscription rule fragment: %w", err))
	}
	resolve := func(name string) (string, error) { return c.resolve(name, fixed, available) }
	if len(document.Content) == 1 && document.Content[0].Kind == yaml.SequenceNode {
		kept := document.Content[0].Content[:0:0]
		dropped := false
		for _, rule := range document.Content[0].Content {
			if rule.Kind != yaml.ScalarNode {
				te := ruleTextError(RuleErrNotString, rule.Line, fmt.Errorf("subscription rule must be a string"))
				if drop != nil && drop(te) {
					dropped = true
					continue
				}
				return "", te
			}
			rewritten, err := rewriteRuleTarget(rule.Value, resolve, rawPolicy...)
			if err != nil {
				te := ruleTextError(RuleErrOther, rule.Line, err)
				if drop != nil && drop(te) {
					dropped = true
					continue
				}
				return "", te
			}
			rule.Value = rewritten
			kept = append(kept, rule)
		}
		if dropped && len(kept) == 0 {
			// Every rule was dropped: an empty list marshals to "[]", which is not nothing. Only then: a list that
			// was empty to begin with keeps its old output.
			return "", nil
		}
		document.Content[0].Content = kept
		raw, err := yaml.Marshal(&document)
		return string(raw), err
	}
	lines := strings.Split(content, "\n")
	for index, line := range lines {
		rewritten, err := rewriteRuleTarget(line, resolve, rawPolicy...)
		if err != nil {
			te := ruleTextError(RuleErrOther, index+1, err)
			if drop != nil && drop(te) {
				lines[index] = ""
				continue
			}
			return "", te
		}
		lines[index] = rewritten
	}
	return strings.Join(lines, "\n"), nil
}

func parseMihomoSubscription(body string) (*yaml.Node, error) {
	var document yaml.Node
	if err := yaml.Unmarshal([]byte(body), &document); err != nil {
		return nil, err
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("subscription YAML must be a mapping")
	}
	var validation map[string]any
	if err := document.Decode(&validation); err != nil {
		return nil, err
	}
	return independentYAMLValue(&document), nil
}

func mihomoBuiltinNames() map[string]bool {
	return map[string]bool{"DIRECT": true, "REJECT": true, "REJECT-DROP": true, "PASS": true, "COMPATIBLE": true, "GLOBAL": true}
}

func (c *lineNameCatalog) mihomoNames(document *yaml.Node) (map[string]bool, map[string]bool, error) {
	fixed, available := mihomoBuiltinNames(), map[string]bool{}
	for _, section := range []string{"proxies", "proxy-groups"} {
		definitions, err := referenceSequence(referenceField(document.Content[0], section))
		if err != nil {
			return nil, nil, err
		}
		for _, definition := range definitions {
			name := referenceString(referenceField(definition, "name"))
			if _, owned := c.lines[name]; owned && section == "proxies" {
				available[name] = true
			} else {
				fixed[name] = true
			}
		}
	}
	return fixed, available, nil
}

func (c *lineNameCatalog) singBoxNames(config map[string]any) (map[string]bool, map[string]bool) {
	fixed, available := map[string]bool{}, map[string]bool{}
	for _, section := range []string{"outbounds", "endpoints"} {
		definitions, _ := config[section].([]any)
		for _, value := range definitions {
			definition, _ := value.(map[string]any)
			name, _ := definition["tag"].(string)
			if _, owned := c.lines[name]; owned && section == "outbounds" {
				available[name] = true
			} else if name != "" {
				fixed[name] = true
			}
		}
	}
	return fixed, available
}

// finishMihomo keeps the formal document in one tree across all phases.
func (c *lineNameCatalog) finishMihomo(body string, generated map[string]bool, origin string) (string, error) {
	document, err := parseMihomoSubscription(body)
	if err != nil {
		return "", err
	}
	if err := c.bindMihomo(document); err != nil {
		return "", err
	}
	if err := pruneMihomoDocument(document, generated, origin); err != nil {
		return "", err
	}
	if err := c.finalizeMihomo(document); err != nil {
		return "", err
	}
	if err := validateMihomoDocument(document); err != nil {
		return "", err
	}
	raw, err := yaml.Marshal(document)
	return string(raw), err
}

func (c *lineNameCatalog) finishSingBox(body string, generated map[string]bool, origin string) (string, error) {
	config, err := parseSingBoxSubscription(body)
	if err != nil {
		return "", err
	}
	if err := c.bindSingBox(config); err != nil {
		return "", err
	}
	if err := pruneSingBoxDocument(config, generated, origin); err != nil {
		return "", err
	}
	if err := c.finalizeSingBox(config); err != nil {
		return "", err
	}
	if err := validateSingBoxDocument(config); err != nil {
		return "", err
	}
	raw, err := json.MarshalIndent(config, "", "  ")
	return string(raw), err
}

func (c *lineNameCatalog) bindMihomo(document *yaml.Node) error {
	for key, kind := range map[string]yaml.Kind{"proxy-groups": yaml.SequenceNode, "sub-rules": yaml.MappingNode} {
		if field := referenceField(document.Content[0], key); field != nil && field.Tag == "!!null" {
			field.Kind, field.Value = kind, ""
			field.Tag = "!!seq"
			if kind == yaml.MappingNode {
				field.Tag = "!!map"
			}
		}
	}
	fixed, available, err := c.mihomoNames(document)
	if err != nil {
		return err
	}
	return transformMihomoReferences(document.Content[0], func(_ string, name string, _ bool) (string, error) {
		return c.resolve(name, fixed, available)
	})
}

func (c *lineNameCatalog) bindSingBox(config map[string]any) error {
	fixed, available := c.singBoxNames(config)
	return transformSingBoxReferences(config, func(_ string, name string, _ bool) (string, error) {
		return c.resolve(name, fixed, available)
	})
}

func (c *lineNameCatalog) finalizeMihomo(document *yaml.Node) error {
	fixed, kept, err := c.mihomoNames(document)
	if err != nil {
		return err
	}
	if err := c.validateBases(kept); err != nil {
		return err
	}
	names := c.allocate(kept, fixed)
	if err := transformMihomoReferences(document.Content[0], func(_ string, name string, _ bool) (string, error) {
		if final, ok := names[name]; ok {
			return final, nil
		}
		return name, nil
	}); err != nil {
		return err
	}
	proxies, _ := referenceSequence(referenceField(document.Content[0], "proxies"))
	for _, proxy := range proxies {
		field := referenceField(proxy, "name")
		if field != nil && names[field.Value] != "" {
			field.Value = names[field.Value]
		}
	}
	c.expandPrivateYAMLValues(document, names)
	return nil
}

func (c *lineNameCatalog) finalizeSingBox(config map[string]any) error {
	fixed, kept := c.singBoxNames(config)
	if err := c.validateBases(kept); err != nil {
		return err
	}
	names := c.allocate(kept, fixed)
	if err := transformSingBoxReferences(config, func(_ string, name string, _ bool) (string, error) {
		if final, ok := names[name]; ok {
			return final, nil
		}
		return name, nil
	}); err != nil {
		return err
	}
	outbounds, _ := config["outbounds"].([]any)
	for _, value := range outbounds {
		outbound := value.(map[string]any)
		tag, _ := outbound["tag"].(string)
		if final, ok := names[tag]; ok {
			outbound["tag"] = final
		}
	}
	c.expandPrivateJSONValues(config, names)
	return nil
}

func (c *lineNameCatalog) validateBases(kept map[string]bool) error {
	for token := range kept {
		if line := c.lines[token]; line.base == "" {
			return fmt.Errorf("empty subscription line name for %d:%s", line.nodeID, line.variantID())
		}
	}
	return nil
}

// A template can copy a generated block into unrelated metadata via YAML
// aliases. Expand only opaque request-local values in those copies, never
// replace user strings that merely resemble public names.
func (c *lineNameCatalog) privateName(value string, names map[string]string) string {
	if final, exists := names[value]; exists {
		return final
	}
	if line, exists := c.lines[value]; exists {
		return line.base
	}
	return value
}

func (c *lineNameCatalog) expandPrivateYAMLValues(node *yaml.Node, names map[string]string) {
	if node.Kind == yaml.ScalarNode {
		node.Value = c.privateName(node.Value, names)
		return
	}
	if node.Kind == yaml.MappingNode {
		kept := make([]*yaml.Node, 0, len(node.Content))
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Value == generatedLineOriginKey && value.Value == c.origin {
				continue
			}
			c.expandPrivateYAMLValues(value, names)
			kept = append(kept, key, value)
		}
		node.Content = kept
		return
	}
	for _, child := range node.Content {
		c.expandPrivateYAMLValues(child, names)
	}
}

func (c *lineNameCatalog) expandPrivateJSONValues(value any, names map[string]string) {
	switch value := value.(type) {
	case map[string]any:
		for key, child := range value {
			if key == generatedLineOriginKey && child == c.origin {
				delete(value, key)
			} else if text, ok := child.(string); ok {
				value[key] = c.privateName(text, names)
			} else {
				c.expandPrivateJSONValues(child, names)
			}
		}
	case []any:
		for i, child := range value {
			if text, ok := child.(string); ok {
				value[i] = c.privateName(text, names)
			} else {
				c.expandPrivateJSONValues(child, names)
			}
		}
	}
}

func emittedRenderItems(items []renderItem, names map[string]bool) []renderItem {
	out := make([]renderItem, 0, len(items))
	for _, item := range items {
		if names[item.name] {
			out = append(out, item)
		}
	}
	return out
}

func parseSingBoxSubscription(body string) (map[string]any, error) {
	var config map[string]any
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&config); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("subscription JSON must contain exactly one object")
	}
	if config == nil {
		return nil, fmt.Errorf("subscription JSON must be an object")
	}
	return config, nil
}
