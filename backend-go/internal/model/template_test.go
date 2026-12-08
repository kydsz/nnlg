package model

import "testing"

func TestInferTemplateByCourseNature(t *testing.T) {
	cases := []struct{ nature, want string }{
		{"专业实践课", TemplatePractice},
		{"创新实践类选修课", TemplatePractice},
		{" 专业实践课 ", TemplatePractice},
		{"理论课", TemplateTheory},
		{"公共基础课", TemplateTheory},
		{"", TemplateTheory},
	}
	for _, c := range cases {
		if got := InferTemplateByCourseNature(c.nature); got != c.want {
			t.Errorf("InferTemplateByCourseNature(%q) = %q, want %q", c.nature, got, c.want)
		}
	}
}
