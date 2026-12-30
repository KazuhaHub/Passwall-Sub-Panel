package handler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// follow_node distinguishes "not said" from false in a request, and a response
// always says it (ADR 0046).
func TestRelayFollowNodeWire(t *testing.T) {
	var dtos []relayLineDTO
	if err := json.Unmarshal([]byte(`[{"address":"a"},{"address":"b","follow_node":false},{"address":"c","follow_node":true}]`), &dtos); err != nil {
		t.Fatal(err)
	}
	lines, err := parseRelays(dtos)
	if err != nil {
		t.Fatal(err)
	}
	if lines[0].FollowNode != nil || lines[1].FollowNode == nil || *lines[1].FollowNode || lines[2].FollowNode == nil || !*lines[2].FollowNode {
		t.Fatalf("parsed %v %v %v", lines[0].FollowNode, lines[1].FollowNode, lines[2].FollowNode)
	}
	raw, err := json.Marshal(relayDTOs([]domain.RelayLine{lines[0], lines[2]}))
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); strings.Count(s, `"follow_node":`) != 2 || !strings.Contains(s, `"follow_node":true`) {
		t.Fatalf("response %s", s)
	}
}
