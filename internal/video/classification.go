// Package video turns parenting videos into reviewed summaries.
package video

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// TopicLabels maps stored topic codes to the names shown on the site.
var TopicLabels = map[string]string{
	"health_care":      "健康與日常照顧",
	"development":      "發展與特殊需求",
	"emotion":          "情緒與心理韌性",
	"discipline":       "管教與教養觀",
	"communication":    "親子溝通與依附",
	"social_safety":    "人際、界線與安全",
	"learning":         "學習與教育選擇",
	"digital_ai":       "數位與 AI",
	"family":           "家庭關係與分工",
	"parent_wellbeing": "父母自我照顧",
	"other":            "其他",
}

// Classification is stored as JSONB in video_analyses.classification.
type Classification struct {
	PrimaryTopic       string   `json:"primary_topic"`
	SecondaryTopics    []string `json:"secondary_topics"`
	AgeStages          []string `json:"age_stages"`
	EvidenceBasis      []string `json:"evidence_basis"`
	ParentingRelevance string   `json:"parenting_relevance"`
	GrowthLinks        []string `json:"growth_links"`
	MedicalAdvice      bool     `json:"medical_advice"`
	Tags               []string `json:"tags"`
	CardSummary        string   `json:"card_summary"`
	// LegacyCategory is only set on rows imported from video_summaries.
	LegacyCategory string `json:"legacy_category,omitempty"`
}

func checkList(name string, got, allowed []string, min, max int) error {
	if len(got) < min || len(got) > max {
		return fmt.Errorf("%s: %d values, want %d to %d", name, len(got), min, max)
	}
	for i, v := range got {
		if allowed != nil && !slices.Contains(allowed, v) {
			return fmt.Errorf("%s: unknown value %q", name, v)
		}
		if slices.Contains(got[:i], v) {
			return fmt.Errorf("%s: duplicate value %q", name, v)
		}
	}
	return nil
}

// Validate checks model output before it is stored.
func (c Classification) Validate() error {
	if TopicLabels[c.PrimaryTopic] == "" {
		return fmt.Errorf("primary_topic: unknown value %q", c.PrimaryTopic)
	}
	for _, t := range c.SecondaryTopics {
		if TopicLabels[t] == "" || t == "other" || t == c.PrimaryTopic {
			return fmt.Errorf("secondary_topics: invalid value %q", t)
		}
	}
	for _, err := range []error{
		checkList("secondary_topics", c.SecondaryTopics, nil, 0, 2),
		checkList("age_stages", c.AgeStages, []string{"嬰幼兒", "幼兒園", "國小", "青春期"}, 0, 4),
		checkList("evidence_basis", c.EvidenceBasis, []string{"research", "professional", "personal"}, 1, 3),
		checkList("parenting_relevance", []string{c.ParentingRelevance}, []string{"high", "medium", "low"}, 1, 1),
		checkList("growth_links", c.GrowthLinks, []string{"height", "weight", "nutrition", "sleep", "exercise", "vision"}, 0, 6),
		checkList("tags", c.Tags, nil, 3, 5),
	} {
		if err != nil {
			return err
		}
	}
	for _, t := range c.Tags {
		if n := utf8.RuneCountInString(t); n < 2 || n > 8 {
			return fmt.Errorf("tags: %q must be 2 to 8 characters", t)
		}
	}
	if n := utf8.RuneCountInString(strings.TrimSpace(c.CardSummary)); n == 0 || n > 60 {
		return fmt.Errorf("card_summary: %d characters, want 1 to 60", n)
	}
	return nil
}

var summaryHeadings = []string{
	"## 影片主題", "## 講者與依據", "## 適用階段", "## 重點摘要", "## 家長可以怎麼做", "## 注意事項",
}

// CheckSummary rejects incomplete answers and replies saying there was no source.
func CheckSummary(md string) error {
	for _, h := range summaryHeadings {
		if !strings.Contains(md, h) {
			return fmt.Errorf("summary is missing %q", h)
		}
	}
	for _, s := range []string{"沒有任何來源", "couldn't find enough context", "could not find enough context"} {
		if strings.Contains(md, s) {
			return fmt.Errorf("summary is unusable: contains %q", s)
		}
	}
	return nil
}
