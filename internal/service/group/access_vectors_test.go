package group

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// The admin UI says why a group may or may not use a line while the labels are
// still being typed, with a TypeScript port of this package's matcher
// (web-react/src/views/admin/access/rules.ts). The port is tested against a
// vectors file; this test holds the file to the matcher. If it fails, correct
// the vectors from the matcher and make the port agree, not the other way round.
func TestAccessVectorsDescribeTheMatcher(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "web-react", "src", "views", "admin", "access", "access.vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	type labels struct {
		Region  string   `json:"region"`
		Tags    []string `json:"tags"`
		Address string   `json:"address"`
	}
	var file struct {
		Node  labels `json:"node"`
		Cases []struct {
			Name   string `json:"name"`
			Filter struct {
				All  bool     `json:"all"`
				Mode string   `json:"mode"`
				Tags []string `json:"tags"`
			} `json:"filter"`
			Line    *labels `json:"line"`
			Blocked bool    `json:"blocked"`
			Gate    string  `json:"gate"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Cases) == 0 {
		t.Fatal("no vectors")
	}
	n := &domain.Node{Region: file.Node.Region, Tags: file.Node.Tags, ServerAddress: file.Node.Address}
	for _, c := range file.Cases {
		f := domain.TagFilter{All: c.Filter.All, Mode: c.Filter.Mode, Tags: c.Filter.Tags}
		gate := ""
		switch {
		case f.Empty():
			gate = "group"
			if Matches(n, f) {
				t.Errorf("%s: an empty condition matched", c.Name)
			}
		case !Matches(n, f):
			gate = "node"
		case c.Line != nil && !lineMatches(n, c.Line.Region, c.Line.Tags, f):
			gate = "line"
		case c.Blocked:
			gate = "server"
		}
		if gate != c.Gate {
			t.Errorf("%s: gate %q, vectors say %q", c.Name, gate, c.Gate)
		}
	}
}
