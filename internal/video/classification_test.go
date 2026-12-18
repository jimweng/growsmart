package video

import (
	"encoding/json"
	"strings"
	"testing"
)

func valid() Classification {
	return Classification{
		PrimaryTopic: "health_care", SecondaryTopics: []string{"family"},
		AgeStages: []string{"國小"}, EvidenceBasis: []string{"professional"},
		ParentingRelevance: "high", GrowthLinks: []string{"height"},
		Tags: []string{"長高迷思", "生長針", "ADHD"}, CardSummary: "了解長高迷思。",
	}
}

func TestValidate(t *testing.T) {
	if err := valid().Validate(); err != nil {
		t.Fatalf("valid classification rejected: %v", err)
	}
	bad := map[string]func(*Classification){
		"unknown topic":       func(c *Classification) { c.PrimaryTopic = "x" },
		"repeats primary":     func(c *Classification) { c.SecondaryTopics = []string{"health_care"} },
		"too many secondary":  func(c *Classification) { c.SecondaryTopics = []string{"family", "emotion", "learning"} },
		"secondary other":     func(c *Classification) { c.SecondaryTopics = []string{"other"} },
		"unknown stage":       func(c *Classification) { c.AgeStages = []string{"大學"} },
		"duplicate stage":     func(c *Classification) { c.AgeStages = []string{"國小", "國小"} },
		"no evidence":         func(c *Classification) { c.EvidenceBasis = nil },
		"unknown relevance":   func(c *Classification) { c.ParentingRelevance = "" },
		"unknown growth link": func(c *Classification) { c.GrowthLinks = []string{"iq"} },
		"too few tags":        func(c *Classification) { c.Tags = []string{"長高"} },
		"tag too long":        func(c *Classification) { c.Tags[0] = strings.Repeat("長", 9) },
		"empty card":          func(c *Classification) { c.CardSummary = " " },
		"card too long":       func(c *Classification) { c.CardSummary = strings.Repeat("長", 61) },
	}
	for name, change := range bad {
		c := valid()
		change(&c)
		if c.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The schema given to the model and the Go validation must allow the same topics.
func TestSchemaTopicsMatchLabels(t *testing.T) {
	var s struct {
		Properties map[string]struct{ Enum []string }
	}
	if err := json.Unmarshal([]byte(classifySchema), &s); err != nil {
		t.Fatal(err)
	}
	topics := s.Properties["primary_topic"].Enum
	if len(topics) != len(TopicLabels) {
		t.Errorf("schema has %d topics, labels have %d", len(topics), len(TopicLabels))
	}
	for _, topic := range topics {
		if TopicLabels[topic] == "" {
			t.Errorf("no label for %q", topic)
		}
	}
}

func TestCheckSummary(t *testing.T) {
	good := strings.Join(summaryHeadings, "\n內容\n")
	if err := CheckSummary(good); err != nil {
		t.Errorf("good summary rejected: %v", err)
	}
	for _, bad := range []string{"", "您的筆記本中目前沒有任何來源", strings.Replace(good, "## 注意事項", "", 1)} {
		if CheckSummary(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, h := range summaryHeadings {
		if !strings.Contains(summarizePrompt, h+"\n") {
			t.Errorf("prompt does not ask for %q", h)
		}
	}
}
