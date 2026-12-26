package skills

import (
	"fmt"
	"strings"
	"testing"
)

var benchStringSink string

func BenchmarkParseFrontmatterLargeBody(b *testing.B) {
	content := "---\nname: synthetic-skill\ndescription: Synthetic benchmark skill\nversion: 1.0.0\nrequired_env: [EXAMPLE_TOKEN]\n---\n\n" + strings.Repeat("Synthetic skill body line for parsing benchmark.\n", 4000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		front, body, ok := parseFrontmatter(content)
		if !ok || front.name == "" {
			b.Fatal("parse failed")
		}
		benchStringSink = body
	}
}

func BenchmarkRenderIndexSorted(b *testing.B) {
	skills := make([]Skill, 0, 120)
	for i := 0; i < 120; i++ {
		skills = append(skills, Skill{Name: fmt.Sprintf("synthetic-skill-%03d", i), LoadName: fmt.Sprintf("synthetic-skill-%03d", i), Description: "Synthetic benchmark description", Category: "general"})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		benchStringSink = RenderIndex(skills)
	}
}
