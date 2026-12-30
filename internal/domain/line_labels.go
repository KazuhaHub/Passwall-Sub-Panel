package domain

import (
	"fmt"
	"slices"
	"strings"
)

// Line label bounds (ADR 0040). They apply to values an administrator
// submits for a line; values copied verbatim from the node are not re-checked
// so a create never fails because of the node's own labels.
const (
	MaxLineRegionBytes = 64
	MaxLineTags        = 32
	MaxLineTagBytes    = 64
)

// NormalizeLineRegion trims surrounding whitespace without changing case.
func NormalizeLineRegion(region string) (string, error) {
	region = strings.TrimSpace(region)
	if len(region) > MaxLineRegionBytes {
		return "", fmt.Errorf("%w: line region exceeds %d bytes", ErrValidation, MaxLineRegionBytes)
	}
	return region, nil
}

// NormalizeLineTags trims each tag, drops empty and duplicate tags while
// keeping the first occurrence's order, and never returns nil, so an explicit
// clear is stored as an empty array rather than an absent value.
func NormalizeLineTags(tags []string) ([]string, error) {
	out := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		if len(tag) > MaxLineTagBytes {
			return nil, fmt.Errorf("%w: line tag exceeds %d bytes", ErrValidation, MaxLineTagBytes)
		}
		seen[tag] = true
		out = append(out, tag)
	}
	if len(out) > MaxLineTags {
		return nil, fmt.Errorf("%w: at most %d tags per line", ErrValidation, MaxLineTags)
	}
	return out, nil
}

// CopyLineTags copies node tags verbatim into a line. It deliberately does not
// normalize: the backfill must keep rendered output byte-identical.
func CopyLineTags(tags []string) []string {
	return append(make([]string, 0, len(tags)), tags...)
}

// SameLineLabels reports whether two sets of labels are the same to every
// reader: region and tags are compared exactly, tag order and repetition do
// not count.
func SameLineLabels(region string, tags []string, otherRegion string, otherTags []string) bool {
	set := func(tags []string) []string {
		out := slices.Clone(tags)
		slices.Sort(out)
		return slices.Compact(out)
	}
	return region == otherRegion && slices.Equal(set(tags), set(otherTags))
}

// ResolveRelayLabels settles every line's labels for a save of its node, whose
// region and tags after that save are given (ADR 0040 §4, ADR 0046 §1).
//
// A line that follows the node takes the node's labels. Any other keeps the
// ones sent; an omitted one keeps the saved line's value, or the node's for a
// new line. A request that does not say whether the line follows (an older
// page, an API caller) leaves a saved line as it was unless it sends different
// labels, and otherwise follows exactly when the labels are the node's.
//
// A line that follows cannot also be given labels: ones that are neither the
// saved line's nor the node's are refused rather than dropped.
//
// IDs must already be reconciled (see ReconcileRelayIDs).
func ResolveRelayLabels(previous, next []RelayLine, region string, tags []string) error {
	known := make(map[string]RelayLine, len(previous))
	for _, line := range previous {
		known[line.ID] = line
	}
	for i := range next {
		line := &next[i]
		prior, existed := known[line.ID]
		if line.ID == "" {
			existed = false
		}
		sent := *line
		if line.RegionUnresolved {
			line.Region = region
			if existed {
				line.Region = prior.Region
			}
			line.RegionUnresolved = false
		}
		if line.TagsUnresolved {
			line.Tags = CopyLineTags(tags)
			if existed {
				line.Tags = CopyLineTags(prior.Tags)
			}
			line.TagsUnresolved = false
		}
		if line.Tags == nil {
			line.Tags = []string{}
		}
		var follow bool
		switch {
		case line.FollowNode != nil:
			follow = *line.FollowNode
		case existed && SameLineLabels(line.Region, line.Tags, prior.Region, prior.Tags):
			follow = prior.FollowNode != nil && *prior.FollowNode
		default:
			follow = SameLineLabels(line.Region, line.Tags, region, tags)
		}
		if follow && line.FollowNode != nil && !sentMatch(sent, region, tags) && !(existed && sentMatch(sent, prior.Region, prior.Tags)) {
			name := line.Name
			if name == "" {
				name = line.Address
			}
			return fmt.Errorf("%w: line %q follows its node and takes the node's region and tags: send follow_node false to give it its own", ErrValidation, name)
		}
		if follow {
			line.Region, line.Tags = region, CopyLineTags(tags)
		}
		line.FollowNode = &follow
	}
	return nil
}

// sentMatch reports whether the labels a request stated, ignoring the ones it
// left out, are these.
func sentMatch(sent RelayLine, region string, tags []string) bool {
	if sent.RegionUnresolved {
		sent.Region = region
	}
	if sent.TagsUnresolved {
		sent.Tags = tags
	}
	return sameTrimmedLabels(sent.Region, sent.Tags, region, tags)
}

// sameTrimmedLabels is SameLineLabels for labels an editor may have tidied.
func sameTrimmedLabels(region string, tags []string, otherRegion string, otherTags []string) bool {
	tidy := func(tags []string) []string {
		out := make([]string, 0, len(tags))
		for _, tag := range tags {
			if tag = strings.TrimSpace(tag); tag != "" {
				out = append(out, tag)
			}
		}
		return out
	}
	return SameLineLabels(strings.TrimSpace(region), tidy(tags), strings.TrimSpace(otherRegion), tidy(otherTags))
}

// ErrUnresolvedLineLabels is returned by storage when a parsing step forgot to
// resolve an omitted field. Failing loudly prevents a silent clear.
var ErrUnresolvedLineLabels = fmt.Errorf("%w: line region/tags were not resolved before storage", ErrValidation)

// CheckRelayLabelsResolved guards the storage boundary.
func CheckRelayLabelsResolved(lines []RelayLine) error {
	for _, line := range lines {
		if line.RegionUnresolved || line.TagsUnresolved {
			return ErrUnresolvedLineLabels
		}
	}
	return nil
}
