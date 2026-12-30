package domain

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestNormalizeLineLabelsTrimDedupeKeepOrderAndCase(t *testing.T) {
	region, err := NormalizeLineRegion("  hk ")
	if err != nil || region != "hk" {
		t.Fatalf("region %q %v", region, err)
	}
	tags, err := NormalizeLineTags([]string{" b ", "", "A", "b", "a", "  "})
	if err != nil || !reflect.DeepEqual(tags, []string{"b", "A", "a"}) {
		t.Fatalf("tags %v %v", tags, err)
	}
	if tags, err := NormalizeLineTags(nil); err != nil || tags == nil || len(tags) != 0 {
		t.Fatal("an explicit empty list must normalize to a non-nil empty slice")
	}
}

func TestNormalizeLineLabelsBounds(t *testing.T) {
	if _, err := NormalizeLineRegion(strings.Repeat("x", MaxLineRegionBytes)); err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeLineRegion(strings.Repeat("x", MaxLineRegionBytes+1)); !errors.Is(err, ErrValidation) {
		t.Fatal("over-long region accepted")
	}
	if _, err := NormalizeLineTags([]string{strings.Repeat("y", MaxLineTagBytes+1)}); !errors.Is(err, ErrValidation) {
		t.Fatal("over-long tag accepted")
	}
	many := make([]string, MaxLineTags+1)
	for i := range many {
		many[i] = strings.Repeat("t", i+1)
	}
	if _, err := NormalizeLineTags(many[:MaxLineTags]); err != nil {
		t.Fatal(err)
	}
	if _, err := NormalizeLineTags(many); !errors.Is(err, ErrValidation) {
		t.Fatal("too many tags accepted")
	}
	// Duplicates do not count against the limit.
	if _, err := NormalizeLineTags(append(many[:MaxLineTags:MaxLineTags], many[0])); err != nil {
		t.Fatal(err)
	}
}

// Invariant 2: an omitted field never clears a saved value; a new line takes
// the node's value; an explicit value always wins.
func TestResolveRelayLabels(t *testing.T) {
	previous := []RelayLine{{ID: "old", Region: "JP", Tags: []string{"cmcc"}}}
	next := []RelayLine{
		{ID: "old", RegionUnresolved: true, TagsUnresolved: true},
		{ID: "new", RegionUnresolved: true, TagsUnresolved: true},
		{ID: "explicit", Region: "", Tags: []string{}},
	}
	nodeTags := []string{"edge"}
	if err := ResolveRelayLabels(previous, next, "US", nodeTags); err != nil {
		t.Fatal(err)
	}
	want := []RelayLine{
		{ID: "old", Region: "JP", Tags: []string{"cmcc"}, FollowNode: follow(false)},
		{ID: "new", Region: "US", Tags: []string{"edge"}, FollowNode: follow(true)},
		{ID: "explicit", Region: "", Tags: []string{}, FollowNode: follow(false)},
	}
	if !reflect.DeepEqual(next, want) {
		t.Fatalf("got %+v", next)
	}
	nodeTags[0] = "mutated"
	if next[1].Tags[0] != "edge" {
		t.Fatal("a new line aliases the node's tag slice")
	}
	if err := CheckRelayLabelsResolved(next); err != nil {
		t.Fatal(err)
	}
	if err := CheckRelayLabelsResolved([]RelayLine{{TagsUnresolved: true}}); !errors.Is(err, ErrUnresolvedLineLabels) {
		t.Fatal("storage guard accepted an unresolved line")
	}
}

func follow(v bool) *bool { return &v }

// ADR 0046 §1: a following line always ends a save with the node's labels; an
// omitted flag is settled from what the request says about the labels.
func TestResolveRelayLabelsFollowNode(t *testing.T) {
	previous := []RelayLine{
		{ID: "f", Region: "US", Tags: []string{"old"}, FollowNode: follow(true)},
		{ID: "s", Region: "JP", Tags: []string{"own"}, FollowNode: follow(false)},
	}
	own, nodeNew := []string{"own"}, []string{"b", "a"}
	cases := []struct {
		name   string
		line   RelayLine
		region string
		tags   []string
		follow bool
	}{
		{"start following, own labels sent back", RelayLine{ID: "s", FollowNode: follow(true), Region: "JP", Tags: own}, "TW", nodeNew, true},
		{"follow, saved line", RelayLine{ID: "f", FollowNode: follow(true), Region: "US", Tags: []string{"old"}}, "TW", nodeNew, true},
		{"stop following keeps the labels sent", RelayLine{ID: "f", FollowNode: follow(false), Region: "US", Tags: own}, "US", own, false},
		{"stop following, labels omitted, keeps the saved ones", RelayLine{ID: "f", FollowNode: follow(false), RegionUnresolved: true, TagsUnresolved: true}, "US", []string{"old"}, false},
		{"flag and labels omitted: still following", RelayLine{ID: "f", RegionUnresolved: true, TagsUnresolved: true}, "TW", nodeNew, true},
		{"flag omitted, saved labels sent back: still following", RelayLine{ID: "f", Region: "US", Tags: []string{"old"}}, "TW", nodeNew, true},
		{"flag omitted, other labels: on its own", RelayLine{ID: "f", Region: "US", Tags: own}, "US", own, false},
		{"flag omitted, the node's labels in any order: follows", RelayLine{ID: "s", Region: "TW", Tags: []string{"a", "b"}}, "TW", nodeNew, true},
		{"flag omitted, own labels sent back: stays separate", RelayLine{ID: "s", Region: "JP", Tags: own}, "JP", own, false},
		{"new line, nothing said: follows", RelayLine{ID: "n", RegionUnresolved: true, TagsUnresolved: true}, "TW", nodeNew, true},
		{"new line, own labels", RelayLine{ID: "n", Region: "TW", Tags: own}, "TW", own, false},
	}
	for _, c := range cases {
		next := []RelayLine{c.line}
		if err := ResolveRelayLabels(previous, next, "TW", nodeNew); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		got := next[0]
		if got.Region != c.region || !reflect.DeepEqual(got.Tags, c.tags) || got.FollowNode == nil || *got.FollowNode != c.follow || got.RegionUnresolved || got.TagsUnresolved {
			t.Errorf("%s: got %q %v follow=%v", c.name, got.Region, got.Tags, got.FollowNode != nil && *got.FollowNode)
		}
	}
}

// An older page and a read-modify-write caller echo follow_node beside labels
// they changed. Dropping the change silently could leave a line open to groups
// the edit meant to shut out, so the contradiction is refused.
func TestResolveRelayLabelsRefusesOwnLabelsOnAFollowingLine(t *testing.T) {
	previous := []RelayLine{{ID: "f", Region: "US", Tags: []string{"old"}, FollowNode: follow(true)}}
	for _, line := range []RelayLine{
		{ID: "f", FollowNode: follow(true), Region: "US", Tags: []string{"Trusted"}},
		{ID: "f", FollowNode: follow(true), Region: "JP", TagsUnresolved: true},
		{ID: "new", FollowNode: follow(true), Region: "JP", Tags: []string{}},
	} {
		if err := ResolveRelayLabels(previous, []RelayLine{line}, "TW", []string{"a"}); !errors.Is(err, ErrValidation) {
			t.Errorf("%+v: accepted (%v)", line, err)
		}
	}
	// Only what was sent can contradict: one field that is the node's own is fine
	// beside an omitted one, whatever the line held before.
	for _, held := range []*bool{follow(true), follow(false)} {
		saved := []RelayLine{{ID: "f", Region: "JP", Tags: []string{"own"}, FollowNode: held}}
		one := []RelayLine{{ID: "f", FollowNode: follow(true), Region: "TW", TagsUnresolved: true}}
		if err := ResolveRelayLabels(saved, one, "TW", []string{"a"}); err != nil {
			t.Errorf("region alone: %v", err)
		}
	}
	// What an older page sends back is trimmed and without repeats: no change.
	raw := []RelayLine{{ID: "f", Region: "US", Tags: []string{"x", " y ", "x"}, FollowNode: follow(true)}}
	if err := ResolveRelayLabels(raw, []RelayLine{{ID: "f", FollowNode: follow(true), Region: "US", Tags: []string{"x", "y"}}}, "TW", nil); err != nil {
		t.Fatal(err)
	}
}
