package render

import (
	"context"
	"testing"

	"github.com/KazuhaHub/passwall-sub-panel/internal/domain"
)

// BenchmarkPersonalRulesPreview is the measurement behind the preview limits in
// preview_limit.go: one preview render (the full pipeline, as a preview always
// takes) of the SHIPPED template and rule set, per client type.
func BenchmarkPersonalRulesPreview(b *testing.B) {
	for _, ct := range []domain.ClientType{domain.ClientMihomo, domain.ClientSingBox} {
		b.Run(string(ct), func(b *testing.B) {
			s, u := seedRenderFixture(b, ct)
			tpl, _ := s.repos.Template.GetDefault(context.Background(), ct)
			user := *u
			user.PersonalRules = "- DOMAIN,example.org,DIRECT"
			b.ReportAllocs()
			for b.Loop() {
				if _, err := s.renderForContext(context.Background(), &user, ct, &previewContext{template: tpl}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
