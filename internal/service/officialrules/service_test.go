package officialrules

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KazuhaHub/passwall-sub-panel/internal/seed"
	"gopkg.in/yaml.v3"
)

// origin is a rules repository's release branch, served locally.
type origin struct {
	t       *testing.T
	server  *httptest.Server
	index   atomic.Value // []byte
	files   map[string][]byte
	fetches atomic.Int32
	down    atomic.Bool
}

func newOrigin(t *testing.T) *origin {
	o := &origin{t: t, files: map[string][]byte{}}
	o.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.fetches.Add(1)
		if o.down.Load() {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		if r.URL.Path == "/v1/index.json" {
			_, _ = w.Write(o.index.Load().([]byte))
			return
		}
		if body, ok := o.files[strings.TrimPrefix(r.URL.Path, "/v1/")]; ok {
			_, _ = w.Write(body)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(o.server.Close)
	return o
}

// publish makes `body` the latest release. change edits the index before it
// is served, for the cases where the index lies.
func (o *origin) publish(serial int, body []byte, change func(map[string]any)) {
	file := fmt.Sprintf("archive/default-rules-%d.yaml", serial)
	o.files[file] = body
	index := map[string]any{
		"format": 1, "serial": serial, "released_at": "2027-01-02T03:04:05Z", "file": file,
		"size": len(body), "sha256": fmt.Sprintf("%x", sha256.Sum256(body)), "rules": 3,
	}
	if change != nil {
		change(index)
	}
	raw, _ := json.Marshal(index)
	o.index.Store(raw)
}

// release builds a rule set file that is the embedded release plus one rule,
// under the given serial, stamped as the rules repository stamps it.
func release(t *testing.T, serial int, rule string) []byte {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal(seed.EmbeddedOfficialRules(), &doc); err != nil {
		t.Fatal(err)
	}
	content := rule + "\n" + doc["content"].(string)
	var order []string
	for _, g := range doc["proxy_group_order"].([]any) {
		order = append(order, g.(string))
	}
	doc["content"] = content
	doc["official"] = map[string]any{
		"serial":         serial,
		"content_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(content))),
		"order_sha256":   fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(order, "\n")))),
	}
	body, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

type fixture struct {
	*Service
	origin      *origin
	configDir   string
	dataDir     string
	now         time.Time
	invalidated int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{origin: newOrigin(t), configDir: t.TempDir(), dataDir: t.TempDir(), now: time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)}
	if err := seed.Ensure(f.configDir); err != nil {
		t.Fatal(err)
	}
	f.Service = New(Config{
		ConfigDir: f.configDir, DataDir: f.dataDir,
		IndexURL: f.origin.server.URL + "/v1/index.json", Client: f.origin.server.Client(),
		Invalidate: func() { f.invalidated++ }, Now: func() time.Time { return f.now },
	})
	return f
}

func (f *fixture) installedContent(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.configDir, "rulesets", "default-rules.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Content string `yaml:"content"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Content
}

const added = "- DOMAIN-SUFFIX,added.example,DIRECT"

func TestStatusBeforeAnyCheckAsksNobody(t *testing.T) {
	f := newFixture(t)
	st := f.Status()
	if !st.Installed.Official || st.Installed.Serial != seed.EmbeddedOfficialRulesSerial() || st.EmbeddedSerial != st.Installed.Serial {
		t.Fatalf("status = %+v", st)
	}
	if st.Latest != nil || st.CheckedAt != nil || st.UpdateAvailable || f.origin.fetches.Load() != 0 {
		t.Fatalf("status = %+v after %d fetches", st, f.origin.fetches.Load())
	}
}

func TestCheckFindsANewerReleaseAndUpdateTakesIt(t *testing.T) {
	f := newFixture(t)
	serial := seed.EmbeddedOfficialRulesSerial() + 3
	f.origin.publish(serial, release(t, serial, added), nil)

	st, err := f.Check(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if st.Latest == nil || st.Latest.Serial != serial || !st.UpdateAvailable || st.CheckedAt == nil || st.LastError != "" {
		t.Fatalf("status = %+v", st)
	}
	if strings.Contains(f.installedContent(t), "added.example") {
		t.Fatal("a check changed the rules")
	}

	dry, err := f.Update(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Outcome != seed.OfficialRulesUpdate || dry.Written || dry.AddedRules != 1 || dry.To != serial || f.invalidated != 0 {
		t.Fatalf("dry run = %+v, invalidated %d", dry, f.invalidated)
	}
	if strings.Contains(f.installedContent(t), "added.example") {
		t.Fatal("a dry run changed the rules")
	}

	got, err := f.Update(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Written || f.invalidated != 1 || !strings.Contains(f.installedContent(t), "added.example") {
		t.Fatalf("update = %+v, invalidated %d", got, f.invalidated)
	}
	if st := f.Status(); st.Installed.Serial != serial || st.UpdateAvailable {
		t.Fatalf("status after update = %+v", st)
	}

	// A new service over the same directories remembers what it saw.
	again := New(Config{ConfigDir: f.configDir, DataDir: f.dataDir, IndexURL: "http://unused.invalid/", Now: func() time.Time { return f.now }})
	if st := again.Status(); st.Latest == nil || st.Latest.Serial != serial || st.CheckedAt == nil {
		t.Fatalf("status after restart = %+v", st)
	}
}

func TestPassiveCheckIsThrottledAndAFailureDoesNotCount(t *testing.T) {
	f := newFixture(t)
	serial := seed.EmbeddedOfficialRulesSerial() + 1
	f.origin.publish(serial, release(t, serial, added), nil)

	f.origin.down.Store(true)
	st, err := f.Check(context.Background(), true)
	if err == nil || st.LastError == "" || st.CheckedAt != nil {
		t.Fatalf("failed check = %+v, %v", st, err)
	}
	// A failure is not a check: the next passive one asks again after the
	// short back-off, not after the long interval.
	f.origin.down.Store(false)
	f.now = f.now.Add(PassiveRetryInterval + time.Second)
	if st, err = f.Check(context.Background(), true); err != nil || st.Latest == nil || st.LastError != "" {
		t.Fatalf("check = %+v, %v", st, err)
	}
	before := f.origin.fetches.Load()
	f.now = f.now.Add(PassiveCheckInterval - time.Minute)
	if _, err = f.Check(context.Background(), true); err != nil || f.origin.fetches.Load() != before {
		t.Fatalf("a passive check inside the interval asked again (%v)", err)
	}
	f.now = f.now.Add(2 * time.Minute)
	if _, err = f.Check(context.Background(), true); err != nil || f.origin.fetches.Load() == before {
		t.Fatalf("a passive check after the interval did not ask (%v)", err)
	}
	before = f.origin.fetches.Load()
	if _, err = f.Check(context.Background(), false); err != nil || f.origin.fetches.Load() == before {
		t.Fatalf("an asked-for check did not ask (%v)", err)
	}
}

func TestUpdateRefusesAReleaseThatDoesNotHoldTogether(t *testing.T) {
	serial := seed.EmbeddedOfficialRulesSerial() + 2
	for name, publish := range map[string]func(t *testing.T, o *origin){
		"another file than the index names": func(t *testing.T, o *origin) {
			o.publish(serial, release(t, serial, added), func(i map[string]any) { i["sha256"] = strings.Repeat("a", 64) })
		},
		"another size": func(t *testing.T, o *origin) {
			o.publish(serial, release(t, serial, added), func(i map[string]any) { i["size"] = 7 })
		},
		"a file that carries another serial": func(t *testing.T, o *origin) {
			o.publish(serial, release(t, serial+1, added), nil)
		},
		"a file whose stamp does not match its rules": func(t *testing.T, o *origin) {
			body := []byte(strings.Replace(string(release(t, serial, added)), "added.example", "other.example", 1))
			o.publish(serial, body, nil)
		},
		"an unknown format": func(t *testing.T, o *origin) {
			o.publish(serial, release(t, serial, added), func(i map[string]any) { i["format"] = 2 })
		},
		"a file outside the release": func(t *testing.T, o *origin) {
			o.publish(serial, release(t, serial, added), func(i map[string]any) { i["file"] = "../../../etc/passwd" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			before := f.installedContent(t)
			publish(t, f.origin)
			if got, err := f.Update(context.Background(), false); err == nil {
				t.Fatalf("update = %+v", got)
			}
			if f.installedContent(t) != before || f.invalidated != 0 {
				t.Fatal("a refused release changed the rules")
			}
			if st := f.Status(); st.LastError == "" {
				t.Fatalf("the refusal is not on the status: %+v", st)
			}
		})
	}
}

// An index is only somebody's word until its file has been checked, so what an
// index said never limits what a later index may say: one bad index must not
// block the releases after it.
func TestABadIndexDoesNotBlockLaterReleases(t *testing.T) {
	f := newFixture(t)
	serial := seed.EmbeddedOfficialRulesSerial() + 1
	f.origin.publish(999999, release(t, serial, added), nil)
	if _, err := f.Update(context.Background(), false); err == nil {
		t.Fatal("a file that carries another serial than its index was accepted")
	}
	f.origin.publish(serial, release(t, serial, added), nil)
	got, err := f.Update(context.Background(), false)
	if err != nil || !got.Written || got.To != serial {
		t.Fatalf("update after the origin was put right = %+v, %v", got, err)
	}
}

// The build's own release is the floor: an index naming an older one is a
// stale copy, and is never shown as the latest.
func TestAnIndexOlderThanTheBuildIsRefused(t *testing.T) {
	f := newFixture(t)
	if seed.EmbeddedOfficialRulesSerial() < 2 {
		t.Skip("needs an embedded serial above 1")
	}
	old := seed.EmbeddedOfficialRulesSerial() - 1
	f.origin.publish(old, release(t, old, added), nil)
	st, err := f.Check(context.Background(), false)
	if err == nil || st.Latest != nil || st.UpdateAvailable {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	f := newFixture(t)
	serial := seed.EmbeddedOfficialRulesSerial() + 1
	f.origin.publish(serial, release(t, serial, added), nil)
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, f.origin.server.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(elsewhere.Close)
	s := New(Config{ConfigDir: f.configDir, DataDir: f.dataDir, IndexURL: elsewhere.URL + "/v1/index.json", Client: elsewhere.Client(), Now: func() time.Time { return f.now }})
	if _, err := s.Update(context.Background(), false); err == nil {
		t.Fatal("a redirect was followed")
	}
	if strings.Contains(f.installedContent(t), "added.example") {
		t.Fatal("rules from behind a redirect were written")
	}
}

// With the origin unreachable, the checks nobody asked for back off instead
// of making every page load wait for a timeout.
func TestFailedPassiveChecksBackOff(t *testing.T) {
	f := newFixture(t)
	f.origin.down.Store(true)
	if _, err := f.Check(context.Background(), true); err == nil {
		t.Fatal("the origin is down")
	}
	before := f.origin.fetches.Load()
	st, err := f.Check(context.Background(), true)
	if err != nil || st.LastError == "" || f.origin.fetches.Load() != before {
		t.Fatalf("second passive check = %+v, %v, %d fetches", st, err, f.origin.fetches.Load()-before)
	}
	f.now = f.now.Add(PassiveRetryInterval + time.Second)
	if _, err = f.Check(context.Background(), true); err == nil || f.origin.fetches.Load() == before {
		t.Fatal("a passive check after the back-off did not ask")
	}
	// Someone asking is never held back.
	before = f.origin.fetches.Load()
	if _, err = f.Check(context.Background(), false); err == nil || f.origin.fetches.Load() == before {
		t.Fatal("an asked-for check was held back")
	}
}

// A request that went away is not a failure of the origin.
func TestACancelledCheckLeavesNoError(t *testing.T) {
	f := newFixture(t)
	serial := seed.EmbeddedOfficialRulesSerial() + 1
	f.origin.publish(serial, release(t, serial, added), nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Check(ctx, false); err == nil {
		t.Fatal("a cancelled check succeeded")
	}
	if st := f.Status(); st.LastError != "" {
		t.Fatalf("status = %+v", st)
	}
}

// The update runs inside the rule set repository's own lock, so it cannot
// land between an editor's read and write.
func TestUpdateWritesUnderTheRepositoryLock(t *testing.T) {
	f := newFixture(t)
	serial := seed.EmbeddedOfficialRulesSerial() + 1
	f.origin.publish(serial, release(t, serial, added), nil)
	held := 0
	s := New(Config{ConfigDir: f.configDir, DataDir: f.dataDir, IndexURL: f.origin.server.URL + "/v1/index.json", Client: f.origin.server.Client(),
		Exclusive: func(fn func()) {
			held++
			if strings.Contains(f.installedContent(t), "added.example") {
				t.Error("the rules were written before the lock was taken")
			}
			fn()
		}})
	if got, err := s.Update(context.Background(), true); err != nil || got.Written || held != 0 {
		t.Fatalf("dry run = %+v, %v, lock taken %d times", got, err, held)
	}
	if got, err := s.Update(context.Background(), false); err != nil || !got.Written || held != 1 {
		t.Fatalf("update = %+v, %v, lock taken %d times", got, err, held)
	}
}

func TestEditedRulesAreReportedAndLeftAlone(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.configDir, "rulesets", "default-rules.yaml")
	raw, _ := os.ReadFile(path)
	edited := strings.Replace(string(raw), "content: |\n", "content: |\n  - DOMAIN,mine.example,DIRECT\n", 1)
	if edited == string(raw) {
		t.Fatal("fixture: no content block")
	}
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	serial := seed.EmbeddedOfficialRulesSerial() + 1
	f.origin.publish(serial, release(t, serial, added), nil)

	st, err := f.Check(context.Background(), false)
	if err != nil || st.Installed.Official || st.UpdateAvailable || st.Latest == nil {
		t.Fatalf("status = %+v, %v", st, err)
	}
	got, err := f.Update(context.Background(), false)
	if err != nil || got.Outcome != seed.OfficialRulesEdited || got.Written || f.invalidated != 0 {
		t.Fatalf("update = %+v, %v", got, err)
	}
}
